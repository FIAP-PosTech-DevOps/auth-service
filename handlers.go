package main

import (
	"crypto/subtle"
	"encoding/json"
	"log"
	"net/http"
	"strings"
)

// CreateKeyRequest é o corpo da requisição de criação de chave.
type CreateKeyRequest struct {
	Name string `json:"name"`
}

// CreateKeyResponse é a resposta da criação de chave.
type CreateKeyResponse struct {
	Name    string `json:"name"`
	Key     string `json:"key"` // A chave em texto plano é retornada APENAS uma vez
	Message string `json:"message"`
}

// writeJSON serializa a resposta e registra no log se a escrita falhar
// (ex.: cliente desconectou no meio da resposta).
func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		log.Printf("Erro ao escrever a resposta: %v", err)
	}
}

// bearerToken extrai a chave do header "Authorization: Bearer <chave>".
func bearerToken(r *http.Request) string {
	return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
}

// healthHandler é um simples endpoint de verificação de saúde
func (a *App) healthHandler(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// validateKeyHandler verifica se uma chave de API (enviada via Header) é válida
func (a *App) validateKeyHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Falha proposital ligada pelo /admin/chaos (demonstração do self-healing).
	if a.faultInjected.Load() {
		logf(ctx, "Falha injetada: /validate devolvendo 500")
		http.Error(w, "Erro interno no serviço de autenticação", http.StatusInternalServerError)
		return
	}

	keyString := bearerToken(r)
	if keyString == "" {
		http.Error(w, "Authorization header não encontrado", http.StatusUnauthorized)
		return
	}

	// Calcula o hash da chave recebida
	keyHash := hashAPIKey(keyString)

	// Verifica se o hash existe no banco de dados
	var id int
	err := a.DB.QueryRowContext(ctx, "SELECT id FROM api_keys WHERE key_hash = $1 AND is_active = true", keyHash).Scan(&id)
	if err != nil {
		// Se não encontrar (sql.ErrNoRows), ou qualquer outro erro, a chave é inválida
		logf(ctx, "Falha na validação da chave (hash: %s...): %v", keyHash[:6], err)
		http.Error(w, "Chave de API inválida ou inativa", http.StatusUnauthorized)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"message": "Chave válida"})
}

// createKeyHandler cria uma nova chave de API
func (a *App) createKeyHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Método não permitido", http.StatusMethodNotAllowed)
		return
	}

	var req CreateKeyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Corpo da requisição inválido", http.StatusBadRequest)
		return
	}

	if req.Name == "" {
		http.Error(w, "O campo 'name' é obrigatório", http.StatusBadRequest)
		return
	}

	// Gera uma nova chave e seu hash
	newKey, err := generateAPIKey()
	if err != nil {
		http.Error(w, "Erro ao gerar a chave", http.StatusInternalServerError)
		return
	}
	newKeyHash := hashAPIKey(newKey)

	// Salva o hash no banco de dados
	var newID int
	err = a.DB.QueryRowContext(r.Context(),
		"INSERT INTO api_keys (name, key_hash) VALUES ($1, $2) RETURNING id",
		req.Name, newKeyHash,
	).Scan(&newID)
	if err != nil {
		logf(r.Context(), "Erro ao salvar a chave no banco: %v", err)
		http.Error(w, "Erro ao salvar a chave", http.StatusInternalServerError)
		return
	}

	logf(r.Context(), "Nova chave criada com sucesso (ID: %d, Name: %s)", newID, req.Name)
	writeJSON(w, http.StatusCreated, CreateKeyResponse{
		Name:    req.Name,
		Key:     newKey, // Retorna a chave em texto plano pela última vez
		Message: "Guarde esta chave com segurança! Você não poderá vê-la novamente.",
	})
}

// --- Middleware ---

// masterKeyAuthMiddleware protege endpoints que só podem ser acessados com a MASTER_KEY
func (a *App) masterKeyAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Comparação em tempo constante: um "!=" comum termina no primeiro
		// caractere diferente, e o tempo de resposta vazaria quantos
		// caracteres iniciais o atacante já acertou (timing attack).
		if subtle.ConstantTimeCompare([]byte(bearerToken(r)), []byte(a.MasterKey)) != 1 {
			http.Error(w, "Acesso não autorizado", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
