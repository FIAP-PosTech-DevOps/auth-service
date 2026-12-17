package main

import (
	"encoding/json"
	"net/http"
)

// Injeção de falha controlada (Fase 4 — demonstração de alerta e self-healing).
//
//	POST /admin/chaos  {"enabled": true}   liga a falha
//	POST /admin/chaos  {"enabled": false}  desliga
//	GET  /admin/chaos                       mostra o estado
//
// Protegido pela MASTER_KEY, como o /admin/keys. Com a falha ligada, o
// /validate devolve 500 em toda chamada: o flag-service e o targeting-service
// passam a recusar as requisições e o evaluation-service responde 502.
//
// O estado fica só na memória do processo, de propósito. Simula a classe de
// falha que o `kubectl rollout restart` de fato corrige (estado interno
// corrompido, conexão presa, vazamento): o pod novo sobe limpo, a taxa de
// 5xx volta a zero e o alerta se resolve sozinho, sem ninguém desligar nada.

type chaosState struct {
	Enabled bool `json:"enabled"`
}

func (a *App) chaosHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, chaosState{Enabled: a.faultInjected.Load()})
	case http.MethodPost:
		var req chaosState
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "Corpo da requisição inválido: esperado {\"enabled\": true|false}", http.StatusBadRequest)
			return
		}
		a.faultInjected.Store(req.Enabled)
		if req.Enabled {
			logf(r.Context(), "CHAOS: falha injetada no /validate — todas as validações vão devolver 500")
		} else {
			logf(r.Context(), "CHAOS: falha desligada manualmente")
		}
		writeJSON(w, http.StatusOK, req)
	default:
		http.Error(w, "Método não permitido", http.StatusMethodNotAllowed)
	}
}
