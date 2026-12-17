package main

import (
	"net/http"
	"strings"
	"testing"
)

func TestChaosExigeMasterKey(t *testing.T) {
	app := &App{MasterKey: "segredo-correto"}
	rec := request(t, app, http.MethodPost, "/admin/chaos", `{"enabled":true}`,
		map[string]string{"Authorization": "Bearer chave-errada"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, esperado 403", rec.Code)
	}
	if app.faultInjected.Load() {
		t.Error("a falha foi ligada sem a MASTER_KEY")
	}
}

func TestChaosLigaEDesligaAFalhaDoValidate(t *testing.T) {
	db, _ := newFakeDB(t, fakeResult{id: 7})
	app := &App{DB: db, MasterKey: "segredo-correto"}
	admin := map[string]string{"Authorization": "Bearer segredo-correto"}
	cliente := map[string]string{"Authorization": "Bearer tm_key_abc"}

	if rec := request(t, app, http.MethodPost, "/admin/chaos", `{"enabled":true}`, admin); rec.Code != http.StatusOK {
		t.Fatalf("ligar: status = %d, esperado 200", rec.Code)
	}
	if rec := request(t, app, http.MethodGet, "/admin/chaos", "", admin); !strings.Contains(rec.Body.String(), `"enabled":true`) {
		t.Errorf("estado inesperado: %s", rec.Body.String())
	}
	if rec := request(t, app, http.MethodGet, "/validate", "", cliente); rec.Code != http.StatusInternalServerError {
		t.Fatalf("com a falha ligada: status = %d, esperado 500", rec.Code)
	}

	if rec := request(t, app, http.MethodPost, "/admin/chaos", `{"enabled":false}`, admin); rec.Code != http.StatusOK {
		t.Fatalf("desligar: status = %d, esperado 200", rec.Code)
	}
	if rec := request(t, app, http.MethodGet, "/validate", "", cliente); rec.Code != http.StatusOK {
		t.Fatalf("com a falha desligada: status = %d, esperado 200", rec.Code)
	}
}

func TestChaosCorpoInvalidoEMetodo(t *testing.T) {
	app := &App{MasterKey: "segredo-correto"}
	admin := map[string]string{"Authorization": "Bearer segredo-correto"}

	if rec := request(t, app, http.MethodPost, "/admin/chaos", `não é json`, admin); rec.Code != http.StatusBadRequest {
		t.Errorf("corpo inválido: status = %d, esperado 400", rec.Code)
	}
	if rec := request(t, app, http.MethodDelete, "/admin/chaos", "", admin); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("DELETE: status = %d, esperado 405", rec.Code)
	}
}
