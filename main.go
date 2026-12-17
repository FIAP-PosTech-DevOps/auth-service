package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/XSAM/otelsql"
	_ "github.com/jackc/pgx/v4/stdlib"
	"github.com/joho/godotenv"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// App agrupa as dependências dos handlers (injeção de dependência).
type App struct {
	DB        *sql.DB
	MasterKey string

	// faultInjected liga a falha proposital do /validate (ver chaos.go).
	// Fica só em memória: um restart do pod volta ao normal, que é
	// exatamente o que o self-healing faz.
	faultInjected atomic.Bool
}

func main() {
	// Carrega o .env para desenvolvimento local. Em produção, isso não fará nada.
	_ = godotenv.Load()

	// Cancelado no SIGTERM do Kubernetes: desligamento gracioso (ver abaixo).
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	shutdownTelemetry, err := setupTelemetry(ctx, "auth-service")
	if err != nil {
		log.Fatalf("Não foi possível iniciar a telemetria: %v", err)
	}

	// --- Configuração ---
	port := os.Getenv("PORT")
	if port == "" {
		port = "8001" // Porta padrão
	}

	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		log.Fatal("DATABASE_URL deve ser definida")
	}

	masterKey := os.Getenv("MASTER_KEY")
	if masterKey == "" {
		log.Fatal("MASTER_KEY deve ser definida")
	}

	// --- Conexão com o Banco ---
	db, err := connectDB(databaseURL)
	if err != nil {
		log.Fatalf("Não foi possível conectar ao banco de dados: %v", err)
	}
	defer func() { _ = db.Close() }()

	app := &App{
		DB:        db,
		MasterKey: masterKey,
	}

	server := &http.Server{
		Addr:    ":" + port,
		Handler: app.routes(),
		// Timeouts explícitos: sem eles um cliente lento (ou malicioso) prende
		// a conexão indefinidamente (ataque do tipo Slowloris).
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	serverErr := make(chan error, 1)
	go func() {
		log.Printf("Serviço de Autenticação (Go) rodando na porta %s", port)
		serverErr <- server.ListenAndServe()
	}()

	select {
	case err := <-serverErr:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Printf("Servidor parou com erro: %v", err)
		}
	case <-ctx.Done():
		log.Println("Sinal de desligamento recebido: encerrando o servidor.")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Printf("Erro ao encerrar o servidor HTTP: %v", err)
	}
	if err := shutdownTelemetry(shutdownCtx); err != nil {
		log.Printf("Erro ao encerrar a telemetria: %v", err)
	}
}

// routes registra as rotas da API. Fica separado do main para os testes
// exercitarem o roteamento real sem subir servidor nem banco.
//
// As rotas de negócio passam pelo otelhttp (span de servidor + contexto do
// `traceparent` recebido do flag-service/targeting-service). O /health fica
// de fora: é chamado pelas probes e só faria ruído.
func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", a.healthHandler)

	// Endpoint público para validar uma chave
	mux.Handle("/validate", traced("/validate", http.HandlerFunc(a.validateKeyHandler)))

	// Endpoint de "admin" para criar chaves, protegido pela MASTER_KEY
	mux.Handle("/admin/keys", traced("/admin/keys", a.masterKeyAuthMiddleware(http.HandlerFunc(a.createKeyHandler))))

	// Injeção de falha para a demonstração de alerta + self-healing (chaos.go)
	mux.Handle("/admin/chaos", traced("/admin/chaos", a.masterKeyAuthMiddleware(http.HandlerFunc(a.chaosHandler))))
	return mux
}

// traced instrumenta um handler com o otelhttp usando a rota como nome do
// span ("GET /validate") e como atributo http.route, dimensão das métricas
// de taxa/erro/latência geradas no Collector (connector spanmetrics).
func traced(route string, h http.Handler) http.Handler {
	withRoute := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		trace.SpanFromContext(r.Context()).SetAttributes(attribute.String("http.route", route))
		h.ServeHTTP(w, r)
	})
	return otelhttp.NewHandler(withRoute, route,
		otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string {
			return r.Method + " " + route
		}),
	)
}

// connectDB inicializa e testa a conexão com o PostgreSQL.
//
// O otelsql envolve o driver pgx: cada consulta vira um span de cliente
// (db.system.name=postgresql) filho da requisição HTTP, e o PostgreSQL
// aparece no Service Map do APM.
func connectDB(databaseURL string) (*sql.DB, error) {
	db, err := otelsql.Open("pgx", databaseURL,
		otelsql.WithAttributes(attribute.String("db.system.name", "postgresql")),
		otelsql.WithSpanOptions(otelsql.SpanOptions{
			// Só as consultas: Ping/ResetSession/Close não ajudam a investigar.
			OmitConnResetSession: true,
			OmitConnPrepare:      true,
			OmitRows:             true,
		}),
	)
	if err != nil {
		return nil, err
	}

	if err = db.Ping(); err != nil {
		return nil, err
	}

	log.Println("Conectado ao PostgreSQL com sucesso!")
	return db, nil
}
