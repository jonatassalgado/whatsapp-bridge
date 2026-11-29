package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// Guarda: o agente registra pelo MCP só com o modo ligado. Desligado, a tool
// responde como ligar, e o registro fica como estava.
func TestMcpAdicionarSoComOModoLigado(t *testing.T) {
	ctx := context.Background()
	args := json.RawMessage(`{"apelido": "eu", "numero": "eu"}`)

	dir := t.TempDir()
	_, b := eloDeTeste(t, dir, opcoesServir{})
	_, err := executar(ctx, b, dir, "destino_adicionar", args)
	if err == nil || !strings.Contains(err.Error(), "serve --destinos") {
		t.Fatalf("desligado, a tool devia dizer como ligar: %v", err)
	}
	if n, _ := b.contarDestinos(ctx); n != 0 {
		t.Fatalf("desligado, o registro mudou: %d destinos", n)
	}
	if _, err := executar(ctx, b, dir, "enviar_destino", json.RawMessage(`{"apelido": "eu", "texto": "oi"}`)); err == nil {
		t.Fatal("desligado, enviar_destino passou")
	}

	dir = t.TempDir()
	_, b = eloDeTeste(t, dir, opcoesServir{destinos: true, destinosMax: destinosPadrao})
	out, err := executar(ctx, b, dir, "destino_adicionar", args)
	if err != nil {
		t.Fatalf("ligado, a tool devia registrar: %v", err)
	}
	if !strings.Contains(out, `"apelido": "eu"`) {
		t.Errorf("a resposta: %s", out)
	}
	var origem string
	b.db.QueryRow(`SELECT origem FROM destinos WHERE apelido = 'eu'`).Scan(&origem)
	if origem != "mcp" {
		t.Errorf("o registro devia lembrar que veio do MCP, lembra %q", origem)
	}
	if out, err := executar(ctx, b, dir, "destino_listar", nil); err != nil || !strings.Contains(out, numeroDaConta) {
		t.Errorf("destino_listar: %s %v", out, err)
	}
	if out, err := executar(ctx, b, dir, "enviar_destino", json.RawMessage(`{"apelido": "eu", "texto": "oi", "chave": "k1"}`)); err != nil || !strings.Contains(out, `"destino": "eu"`) {
		t.Errorf("enviar_destino: %s %v", out, err)
	}
	if _, err := executar(ctx, b, dir, "destino_remover", json.RawMessage(`{"apelido": "eu"}`)); err != nil {
		t.Errorf("destino_remover: %v", err)
	}
	if n, _ := b.contarDestinos(ctx); n != 0 {
		t.Errorf("depois de remover sobraram %d", n)
	}
}
