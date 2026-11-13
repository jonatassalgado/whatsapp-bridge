package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func bancoCanal(t *testing.T) *Banco {
	t.Helper()
	b, err := AbrirBanco(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Fechar() })
	return b
}

// Grava uma postagem num instante escolhido, para o teste andar no tempo.
func postadaEm(t *testing.T, b *Banco, canal, texto string, em time.Time) {
	t.Helper()
	_, err := b.db.Exec(`INSERT INTO postagens (canal, texto, estado, em, msg_id) VALUES (?, ?, 'postado', ?, 'x')`,
		canal, texto, em.Unix())
	if err != nil {
		t.Fatal(err)
	}
}

const cumbia = "120363000000000001@newsletter"
const outro = "120363000000000002@newsletter"

// Guarda: o modo canal nunca alcança pessoa, grupo ou lista de transmissão.
func TestCanalDestinoSoAceitaCanal(t *testing.T) {
	if _, err := canalDestino(cumbia); err != nil {
		t.Fatalf("canal recusado: %v", err)
	}
	for _, s := range []string{"5551999999999@s.whatsapp.net", "123-456@g.us", "status@broadcast", "123@lid"} {
		if _, err := canalDestino(s); err == nil {
			t.Errorf("%s passou pelo modo canal", s)
		}
	}
}

// Guarda: o modo conversa continua recusando canal (a promessa do modo com prévia).
func TestModoConversaSegueRecusandoCanal(t *testing.T) {
	if _, err := destino(cumbia); err == nil {
		t.Fatal("o modo conversa aceitou um canal")
	}
}

// Guarda: as travas do modo canal, cada uma pelo seu motivo.
func TestCabeNoCanal(t *testing.T) {
	ctx := context.Background()
	agora := time.Now()

	t.Run("banco vazio passa", func(t *testing.T) {
		if err := bancoCanal(t).CabeNoCanal(ctx, cumbia, "a", agora); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("espaço mínimo entre postagens", func(t *testing.T) {
		b := bancoCanal(t)
		postadaEm(t, b, outro, "x", agora.Add(-10*time.Second))
		err := b.CabeNoCanal(ctx, cumbia, "a", agora)
		if err == nil || !strings.Contains(err.Error(), "espere") {
			t.Fatalf("esperava a recusa do espaço, veio %v", err)
		}
	})
	t.Run("mesmo texto no mesmo canal em 24 h", func(t *testing.T) {
		b := bancoCanal(t)
		postadaEm(t, b, cumbia, "sexta tem cumbia", agora.Add(-5*time.Hour))
		if err := b.CabeNoCanal(ctx, cumbia, "sexta tem cumbia", agora); err == nil {
			t.Fatal("o mesmo texto passou")
		}
		if err := b.CabeNoCanal(ctx, outro, "sexta tem cumbia", agora); err != nil {
			t.Fatalf("o mesmo texto em OUTRO canal foi recusado: %v", err)
		}
	})
	t.Run("teto por canal por hora", func(t *testing.T) {
		b := bancoCanal(t)
		for i := 0; i < canalHoraCanal; i++ {
			postadaEm(t, b, cumbia, string(rune('a'+i)), agora.Add(-time.Duration(50-i*5)*time.Minute))
		}
		if err := b.CabeNoCanal(ctx, cumbia, "novo", agora); err == nil || !strings.Contains(err.Error(), "neste canal") {
			t.Fatalf("esperava o teto do canal, veio %v", err)
		}
		if err := b.CabeNoCanal(ctx, outro, "novo", agora); err != nil {
			t.Fatalf("outro canal foi barrado pelo teto do primeiro: %v", err)
		}
	})
	t.Run("teto total por hora", func(t *testing.T) {
		b := bancoCanal(t)
		for i := 0; i < canalHoraTotal; i++ {
			c := "12036300000000" + string(rune('a'+i)) + "@newsletter"
			postadaEm(t, b, c, "t", agora.Add(-time.Duration(55-i*4)*time.Minute))
		}
		if err := b.CabeNoCanal(ctx, cumbia, "novo", agora); err == nil || !strings.Contains(err.Error(), "somando") {
			t.Fatalf("esperava o teto total, veio %v", err)
		}
	})
	t.Run("teto do dia", func(t *testing.T) {
		b := bancoCanal(t)
		for i := 0; i < canalDiaTotal; i++ {
			postadaEm(t, b, outro, string(rune('A'+i)), agora.Add(-2*time.Hour-time.Duration(i)*20*time.Minute))
		}
		if err := b.CabeNoCanal(ctx, cumbia, "novo", agora); err == nil || !strings.Contains(err.Error(), "24 h") {
			t.Fatalf("esperava o teto do dia, veio %v", err)
		}
	})
	t.Run("recusada não conta", func(t *testing.T) {
		b := bancoCanal(t)
		b.GravarPostagem(ctx, cumbia, pedidoPostar{Texto: "a"}, "recusado", "teste", "")
		if err := b.CabeNoCanal(ctx, cumbia, "a", agora); err != nil {
			t.Fatalf("uma recusa contou como postagem: %v", err)
		}
	})
}

// Guarda: a mesma chave devolve a postagem que já saiu, e só a que saiu.
func TestPostagemDaChave(t *testing.T) {
	ctx := context.Background()
	b := bancoCanal(t)
	if _, _, ok := b.PostagemDaChave(ctx, cumbia, "evt-1"); ok {
		t.Fatal("achou chave em banco vazio")
	}
	b.GravarPostagem(ctx, cumbia, pedidoPostar{Texto: "a", Chave: "evt-1"}, "recusado", "x", "")
	if _, _, ok := b.PostagemDaChave(ctx, cumbia, "evt-1"); ok {
		t.Fatal("uma recusa virou postagem da chave")
	}
	b.GravarPostagem(ctx, cumbia, pedidoPostar{Texto: "a", Chave: "evt-1"}, "postado", "", "MSG1")
	id, _, ok := b.PostagemDaChave(ctx, cumbia, "evt-1")
	if !ok || id != "MSG1" {
		t.Fatalf("esperava MSG1, veio %q %v", id, ok)
	}
	if _, _, ok := b.PostagemDaChave(ctx, outro, "evt-1"); ok {
		t.Fatal("a chave vazou para outro canal")
	}
}

// Guarda: o modo canal vem desligado, e só --canais o liga.
func TestOpcoesServir(t *testing.T) {
	o, err := lerOpcoesServir(nil)
	if err != nil || o.canais || o.numero != "" {
		t.Fatalf("sem argumento: %+v %v", o, err)
	}
	o, err = lerOpcoesServir([]string{"--canais", "--numero", "+55 51 99999-0000"})
	if err != nil || !o.canais || o.numero != "+55 51 99999-0000" {
		t.Fatalf("%+v %v", o, err)
	}
	if _, err := lerOpcoesServir([]string{"--disparo"}); err == nil {
		t.Fatal("opção desconhecida passou")
	}
}

// Guarda: imagem só JPEG ou PNG, e com teto.
func TestLerImagem(t *testing.T) {
	dir := t.TempDir()
	png := filepath.Join(dir, "a.png")
	os.WriteFile(png, []byte("\x89PNG\r\n\x1a\n0000"), 0o600)
	if _, err := lerImagem(png); err != nil {
		t.Fatalf("png recusado: %v", err)
	}
	txt := filepath.Join(dir, "a.txt")
	os.WriteFile(txt, []byte("oi"), 0o600)
	if _, err := lerImagem(txt); err == nil {
		t.Fatal("texto passou como imagem")
	}
}
