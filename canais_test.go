package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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

// O mesmo, com a série que a postagem levou.
func postadaEmSerie(t *testing.T, b *Banco, canal, texto, serie string, em time.Time) {
	t.Helper()
	_, err := b.db.Exec(`INSERT INTO postagens (canal, texto, serie, estado, em, msg_id) VALUES (?, ?, ?, 'postado', ?, 'x')`,
		canal, texto, serie, em.Unix())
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
		if err := bancoCanal(t).CabeNoCanal(ctx, cumbia, "a", "", agora); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("espaço mínimo entre postagens", func(t *testing.T) {
		b := bancoCanal(t)
		postadaEm(t, b, outro, "x", agora.Add(-10*time.Second))
		err := b.CabeNoCanal(ctx, cumbia, "a", "", agora)
		if err == nil || !strings.Contains(err.Error(), "espere") {
			t.Fatalf("esperava a recusa do espaço, veio %v", err)
		}
	})
	t.Run("mesmo texto no mesmo canal em 24 h", func(t *testing.T) {
		b := bancoCanal(t)
		postadaEm(t, b, cumbia, "sexta tem cumbia", agora.Add(-5*time.Hour))
		if err := b.CabeNoCanal(ctx, cumbia, "sexta tem cumbia", "", agora); err == nil {
			t.Fatal("o mesmo texto passou")
		}
		if err := b.CabeNoCanal(ctx, outro, "sexta tem cumbia", "", agora); err != nil {
			t.Fatalf("o mesmo texto em OUTRO canal foi recusado: %v", err)
		}
	})
	t.Run("teto por canal por hora", func(t *testing.T) {
		b := bancoCanal(t)
		// 59 mensagens na última hora, de 50 s em 50 s: a 60ª ainda cabe.
		for i := 0; i < canalHoraCanal-1; i++ {
			postadaEm(t, b, cumbia, fmt.Sprintf("m%d", i), agora.Add(-time.Duration(3300-i*50)*time.Second))
		}
		if err := b.CabeNoCanal(ctx, cumbia, "a 60ª", "", agora); err != nil {
			t.Fatalf("a 60ª mensagem da hora foi recusada: %v", err)
		}
		postadaEm(t, b, cumbia, "a 60ª", agora.Add(-60*time.Second))
		if err := b.CabeNoCanal(ctx, cumbia, "a 61ª", "", agora); err == nil || !strings.Contains(err.Error(), "neste canal") {
			t.Fatalf("esperava o teto do canal na 61ª mensagem, veio %v", err)
		}
		if err := b.CabeNoCanal(ctx, outro, "novo", "", agora); err != nil {
			t.Fatalf("outro canal foi barrado pelo teto do primeiro: %v", err)
		}
	})
	t.Run("teto total por hora", func(t *testing.T) {
		b := bancoCanal(t)
		for i := 0; i < canalHoraTotal; i++ {
			c := fmt.Sprintf("1203630000%06d@newsletter", i)
			postadaEm(t, b, c, "t", agora.Add(-time.Duration(3300-i*25)*time.Second))
		}
		if err := b.CabeNoCanal(ctx, cumbia, "novo", "", agora); err == nil || !strings.Contains(err.Error(), "somando") {
			t.Fatalf("esperava o teto total, veio %v", err)
		}
	})
	t.Run("teto do dia", func(t *testing.T) {
		b := bancoCanal(t)
		for i := 0; i < canalDiaTotal; i++ {
			postadaEm(t, b, outro, fmt.Sprintf("d%d", i), agora.Add(-2*time.Hour-time.Duration(i)*3*time.Minute))
		}
		if err := b.CabeNoCanal(ctx, cumbia, "novo", "", agora); err == nil || !strings.Contains(err.Error(), "24 h") {
			t.Fatalf("esperava o teto do dia, veio %v", err)
		}
	})
	t.Run("recusada não conta", func(t *testing.T) {
		b := bancoCanal(t)
		b.GravarPostagem(ctx, cumbia, pedidoPostar{Texto: "a"}, "recusado", "teste", "")
		if err := b.CabeNoCanal(ctx, cumbia, "a", "", agora); err != nil {
			t.Fatalf("uma recusa contou como postagem: %v", err)
		}
	})
}

// Guarda: a série encurta o ESPAÇO entre mensagens do mesmo post, e só ele.
func TestEspacoDaSerie(t *testing.T) {
	ctx := context.Background()
	agora := time.Now()

	t.Run("mesma série, 3 s depois, passa", func(t *testing.T) {
		b := bancoCanal(t)
		postadaEmSerie(t, b, cumbia, "cabeçalho", "quarta-18", agora.Add(-canalEspacoSerie))
		if err := b.CabeNoCanal(ctx, cumbia, "primeira", "quarta-18", agora); err != nil {
			t.Fatalf("a mensagem seguinte da mesma série foi recusada: %v", err)
		}
	})
	t.Run("mesma série, antes dos 3 s, espera o que falta", func(t *testing.T) {
		b := bancoCanal(t)
		postadaEmSerie(t, b, cumbia, "cabeçalho", "quarta-18", agora.Add(-time.Second))
		err := b.CabeNoCanal(ctx, cumbia, "primeira", "quarta-18", agora)
		if err == nil || !strings.Contains(err.Error(), "espere") {
			t.Fatalf("esperava a recusa do espaço da série, veio %v", err)
		}
		if d, ok := esperaDoErro(err); !ok || d <= 0 || d > canalEspacoSerie {
			t.Fatalf("a recusa devia dizer quanto esperar (até %s), veio %v %v", canalEspacoSerie, d, ok)
		}
	})
	t.Run("outra série, dentro de 60 s, é recusada", func(t *testing.T) {
		b := bancoCanal(t)
		postadaEmSerie(t, b, cumbia, "cabeçalho", "quarta-18", agora.Add(-10*time.Second))
		err := b.CabeNoCanal(ctx, cumbia, "outro post", "quinta-19", agora)
		if err == nil || !strings.Contains(err.Error(), "espere") {
			t.Fatalf("esperava a recusa dos 60 s entre posts, veio %v", err)
		}
		if d, ok := esperaDoErro(err); !ok || d <= canalEspacoSerie || d > canalEspaco {
			t.Fatalf("a recusa devia pedir até %s, veio %v %v", canalEspaco, d, ok)
		}
		// Passados os 60 s, o post seguinte sai.
		b2 := bancoCanal(t)
		postadaEmSerie(t, b2, cumbia, "x", "quarta-18", agora.Add(-canalEspaco))
		if err := b2.CabeNoCanal(ctx, cumbia, "outro post", "quinta-19", agora); err != nil {
			t.Fatalf("o post seguinte, 60 s depois, foi recusado: %v", err)
		}
	})
	t.Run("sem série não ganha o espaço curto", func(t *testing.T) {
		b := bancoCanal(t)
		postadaEmSerie(t, b, cumbia, "cabeçalho", "quarta-18", agora.Add(-10*time.Second))
		if err := b.CabeNoCanal(ctx, cumbia, "avulsa", "", agora); err == nil {
			t.Fatal("uma postagem sem série passou 10 s depois de outra")
		}
		semSerie := bancoCanal(t)
		postadaEm(t, semSerie, cumbia, "avulsa", agora.Add(-10*time.Second))
		if err := semSerie.CabeNoCanal(ctx, cumbia, "da série", "quarta-18", agora); err == nil {
			t.Fatal("uma mensagem de série passou 10 s depois de uma postagem sem série")
		}
	})
	t.Run("a série vale dentro de um canal só", func(t *testing.T) {
		b := bancoCanal(t)
		postadaEmSerie(t, b, outro, "cabeçalho", "quarta-18", agora.Add(-10*time.Second))
		if err := b.CabeNoCanal(ctx, cumbia, "primeira", "quarta-18", agora); err == nil {
			t.Fatal("a mesma série em outro canal ganhou o espaço curto")
		}
	})
	t.Run("a série não afrouxa o teto da hora", func(t *testing.T) {
		b := bancoCanal(t)
		for i := 0; i < canalHoraCanal-1; i++ {
			postadaEmSerie(t, b, cumbia, fmt.Sprintf("m%d", i), "quarta-18", agora.Add(-time.Duration(3300-i*50)*time.Second))
		}
		postadaEmSerie(t, b, cumbia, "a 60ª", "quarta-18", agora.Add(-canalEspacoSerie))
		if err := b.CabeNoCanal(ctx, cumbia, "mais uma", "quarta-18", agora); err == nil || !strings.Contains(err.Error(), "neste canal") {
			t.Fatalf("esperava o teto do canal mesmo dentro da série, veio %v", err)
		}
	})
	t.Run("o texto repetido segue barrado", func(t *testing.T) {
		b := bancoCanal(t)
		postadaEmSerie(t, b, cumbia, "*Quarta, 18 de novembro*", "quarta-18", agora.Add(-time.Minute))
		if err := b.CabeNoCanal(ctx, cumbia, "*Quarta, 18 de novembro*", "quinta-19", agora); err == nil {
			t.Fatal("o mesmo cabeçalho passou em outro post")
		}
		if err := b.CabeNoCanal(ctx, cumbia, "*Quinta, 19 de novembro*", "quinta-19", agora); err != nil {
			t.Fatalf("um cabeçalho novo foi recusado: %v", err)
		}
	})
	t.Run("a postagem guarda a série", func(t *testing.T) {
		b := bancoCanal(t)
		b.GravarPostagem(ctx, cumbia, pedidoPostar{Texto: "a", Serie: "quarta-18"}, "postado", "", "M1")
		b.GravarPostagem(ctx, cumbia, pedidoPostar{Texto: "b"}, "postado", "", "M2")
		var com, sem sql.NullString
		b.db.QueryRow(`SELECT serie FROM postagens WHERE msg_id = 'M1'`).Scan(&com)
		b.db.QueryRow(`SELECT serie FROM postagens WHERE msg_id = 'M2'`).Scan(&sem)
		if !com.Valid || com.String != "quarta-18" || sem.Valid {
			t.Fatalf("série gravada: %+v e %+v", com, sem)
		}
	})
}

// Guarda: o banco da 0.3.0, sem a coluna da série, abre, migra, mantém o que
// tinha, e um binário da 0.3.0 ainda no ar segue gravando nele.
func TestBancoSemAColunaDaSerieAindaAbre(t *testing.T) {
	ctx := context.Background()
	caminho := filepath.Join(t.TempDir(), "velho.db")
	velho, err := sql.Open("sqlite", "file:"+caminho+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	// O banco como a 0.3.0 o deixou: esquema base, migrações 1 a 3, user_version 3.
	for _, e := range []string{esquema, esquemaEnvios, esquemaEstado} {
		if _, err := velho.Exec(e); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range migracoes {
		if m.versao > 3 {
			break
		}
		if _, err := velho.Exec(m.sql); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := velho.Exec("PRAGMA user_version = 3"); err != nil {
		t.Fatal(err)
	}
	agora := time.Now()
	if _, err := velho.Exec(`INSERT INTO postagens (canal, chave, texto, estado, em, msg_id) VALUES (?, 'evt-1', 'sexta tem cumbia', 'postado', ?, 'ANTIGA')`,
		cumbia, agora.Add(-2*time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	velho.Close()

	b, err := AbrirBanco(caminho)
	if err != nil {
		t.Fatalf("abrir o banco da 0.3.0: %v", err)
	}
	defer b.Fechar()
	if v := versaoDe(t, caminho); v != ultimaVersao() {
		t.Errorf("user_version = %d, esperava %d", v, ultimaVersao())
	}
	// A linha antiga sobreviveu, sem série, e a chave dela segue valendo.
	if id, _, ok := b.PostagemDaChave(ctx, cumbia, "evt-1"); !ok || id != "ANTIGA" {
		t.Fatalf("a postagem de antes da migração sumiu: %q %v", id, ok)
	}
	var serie sql.NullString
	if err := b.db.QueryRow(`SELECT serie FROM postagens WHERE msg_id = 'ANTIGA'`).Scan(&serie); err != nil || serie.Valid {
		t.Fatalf("a linha antiga devia ter série NULL: %+v %v", serie, err)
	}
	// O binário da 0.3.0 não conhece a coluna e grava sem ela.
	if _, err := b.db.Exec(`INSERT INTO postagens (canal, texto, estado, em, msg_id) VALUES (?, 'do binário velho', 'postado', ?, 'VELHA')`,
		cumbia, agora.Add(-10*time.Second).Unix()); err != nil {
		t.Fatalf("o binário velho não consegue gravar no banco migrado: %v", err)
	}
	// Linha sem série não dá o espaço curto, e o texto que já saiu continua barrado.
	if err := b.CabeNoCanal(ctx, cumbia, "novo", "quarta-18", agora); err == nil || !strings.Contains(err.Error(), "espere") {
		t.Fatalf("esperava os 60 s depois de uma postagem sem série, veio %v", err)
	}
	if err := b.CabeNoCanal(ctx, cumbia, "sexta tem cumbia", "", agora); err == nil {
		t.Fatal("o texto de uma postagem antiga voltou a passar")
	}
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

// Guarda: o arquivo da série, item a item, e o que ele recusa antes de postar.
func TestParseSerie(t *testing.T) {
	itens, err := parseSerie([]byte(`[
		{"texto": "*Quarta, 18 de novembro*"},
		{"texto": "  Sexta tem cumbia  ", "imagem": "/tmp/cartaz.jpg"},
		{"imagem": "/tmp/mapa.png"}
	]`), &regrasCanal)
	if err != nil {
		t.Fatal(err)
	}
	if len(itens) != 3 || itens[0].Texto != "*Quarta, 18 de novembro*" || itens[0].Imagem != "" {
		t.Fatalf("o item de só texto: %+v", itens)
	}
	if itens[1].Texto != "Sexta tem cumbia" || itens[1].Imagem != "/tmp/cartaz.jpg" {
		t.Fatalf("o item de imagem com legenda: %+v", itens[1])
	}
	if itens[2].Texto != "" || itens[2].Imagem != "/tmp/mapa.png" {
		t.Fatalf("o item de só imagem: %+v", itens[2])
	}

	for nome, json := range map[string]string{
		"vazia":              `[]`,
		"nula":               `null`,
		"item sem nada":      `[{"texto": "a"}, {"texto": "  "}]`,
		"campo desconhecido": `[{"texto": "a", "imagen": "/tmp/a.jpg"}]`,
		"não é lista":        `{"texto": "a"}`,
		"lixo depois":        `[{"texto": "a"}] []`,
		"texto enorme":       `[{"texto": "` + strings.Repeat("a", textoSemPreviaMax+1) + `"}]`,
		"não é JSON":         `quarta, sexta`,
	} {
		if _, err := parseSerie([]byte(json), &regrasCanal); err == nil {
			t.Errorf("%s: a série passou", nome)
		}
	}
	if _, err := parseSerie([]byte(`[{"texto": "a"}, {}]`), &regrasCanal); err == nil || !strings.Contains(err.Error(), "item 2") {
		t.Errorf("o erro devia nomear o item 2: %v", err)
	}
}

// Guarda: a série pelo arquivo e a chave de cada item, que é o que torna a repetição segura.
func TestChaveDoItem(t *testing.T) {
	if s := serieDoArquivo("/home/a/posts/quarta-18.json"); s != "quarta-18" {
		t.Errorf("série do arquivo = %q", s)
	}
	if s := serieDoArquivo("quarta-18"); s != "quarta-18" {
		t.Errorf("série de arquivo sem extensão = %q", s)
	}
	for n, esperada := range map[int]string{1: "quarta-18-01", 9: "quarta-18-09", 19: "quarta-18-19", 100: "quarta-18-100"} {
		if c := chaveDoItem("quarta-18", n); c != esperada {
			t.Errorf("chave do item %d = %q, esperava %q", n, c, esperada)
		}
	}
}

// Guarda: o arquivo da série é conferido por inteiro, imagens incluídas, antes do primeiro item sair.
func TestLerSerieConfereAsImagens(t *testing.T) {
	dir := t.TempDir()
	png := filepath.Join(dir, "a.png")
	os.WriteFile(png, []byte("\x89PNG\r\n\x1a\n0000"), 0o600)
	escreve := func(corpo string) string {
		f := filepath.Join(dir, "s.json")
		os.WriteFile(f, []byte(corpo), 0o600)
		return f
	}
	itens, err := lerSerie(escreve(`[{"texto": "a"}, {"imagem": `+jsonDe(png)+`}]`), &regrasCanal)
	if err != nil || len(itens) != 2 || itens[1].Imagem != png {
		t.Fatalf("série válida: %+v %v", itens, err)
	}
	_, err = lerSerie(escreve(`[{"texto": "a"}, {"imagem": `+jsonDe(filepath.Join(dir, "falta.png"))+`}]`), &regrasCanal)
	if err == nil || !strings.Contains(err.Error(), "item 2") {
		t.Fatalf("imagem que não existe devia parar antes de postar, nomeando o item 2: %v", err)
	}
	if _, err := lerSerie(filepath.Join(dir, "nao-existe.json"), &regrasCanal); err == nil {
		t.Fatal("arquivo que não existe passou")
	}
}

// O caminho como string JSON: no Windows ele tem \, que no JSON é escape.
func jsonDe(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// O daemon de mentira do teste: responde item a item, como o `canal postar` responderia.
type daemonFalso struct {
	rotas   []string
	pedidos []pedidoPostar
	resp    func(n int, p pedidoPostar) (map[string]any, error)
}

func (d *daemonFalso) pedir(_ context.Context, rota string, corpo any) (map[string]any, error) {
	if rota != "/canal/postar" && rota != "/destino/enviar" {
		return nil, fmt.Errorf("rota inesperada %s", rota)
	}
	p := corpo.(pedidoPostar)
	d.rotas = append(d.rotas, rota)
	d.pedidos = append(d.pedidos, p)
	return d.resp(len(d.pedidos), p)
}

func postado(p pedidoPostar) map[string]any {
	return map[string]any{"id": "ID-" + p.Chave, "canal": p.Canal}
}

// Guarda: a série posta na ordem, pela rota do `canal postar`, uma mensagem por vez,
// com a chave e a série em cada uma, e espera o espaço entre uma e outra.
func TestPostarSerieNaOrdem(t *testing.T) {
	itens := []itemSerie{{Texto: "cabeçalho"}, {Texto: "legenda", Imagem: "/tmp/a.jpg"}, {Imagem: "/tmp/b.png"}}
	d := &daemonFalso{resp: func(_ int, p pedidoPostar) (map[string]any, error) { return postado(p), nil }}
	var esperas []time.Duration
	var saida, aviso bytes.Buffer
	err := postarSerie(context.Background(), d, cliCanal, cumbia, "quarta-18", itens, &saida, &aviso,
		func(x time.Duration) { esperas = append(esperas, x) })
	if err != nil {
		t.Fatal(err)
	}
	if len(d.pedidos) != 3 {
		t.Fatalf("foram %d pedidos, esperava 3", len(d.pedidos))
	}
	for i, p := range d.pedidos {
		if p.Canal != cumbia || p.Serie != "quarta-18" || p.Chave != chaveDoItem("quarta-18", i+1) ||
			p.Texto != itens[i].Texto || p.Imagem != itens[i].Imagem {
			t.Errorf("pedido %d fora do esperado: %+v", i+1, p)
		}
	}
	if len(esperas) != 2 || esperas[0] < canalEspacoSerie || esperas[1] < canalEspacoSerie {
		t.Errorf("entre três itens esperava duas esperas de pelo menos %s, veio %v", canalEspacoSerie, esperas)
	}
	linhas := strings.Split(strings.TrimSpace(saida.String()), "\n")
	if len(linhas) != 3 || !strings.Contains(linhas[0], `"estado":"postado"`) || !strings.Contains(linhas[2], `"item":3`) {
		t.Errorf("uma linha por item, esperava 3: %q", saida.String())
	}
}

// Guarda: o que já saiu é pulado, sem esperar, e a série retoma no primeiro que não saiu.
func TestPostarSerieRetomaDoPrimeiroQueNaoSaiu(t *testing.T) {
	itens := []itemSerie{{Texto: "a"}, {Texto: "b"}, {Texto: "c"}}
	d := &daemonFalso{resp: func(n int, p pedidoPostar) (map[string]any, error) {
		r := postado(p)
		if n <= 2 { // os dois primeiros já tinham saído: o daemon devolve a postagem da chave
			r["repetida"] = true
		}
		return r, nil
	}}
	var esperas []time.Duration
	var saida bytes.Buffer
	err := postarSerie(context.Background(), d, cliCanal, cumbia, "s", itens, &saida, &bytes.Buffer{},
		func(x time.Duration) { esperas = append(esperas, x) })
	if err != nil {
		t.Fatal(err)
	}
	if len(esperas) != 0 {
		t.Errorf("pular o que já saiu não espera: %v", esperas)
	}
	if n := strings.Count(saida.String(), `"estado":"pulado"`); n != 2 || !strings.Contains(saida.String(), `"estado":"postado"`) {
		t.Errorf("esperava 2 pulados e 1 postado: %q", saida.String())
	}
}

// Guarda: "espere N s" espera N s e tenta de novo, até 3 vezes; passada a espera, segue.
func TestPostarSerieEsperaEATentaDeNovo(t *testing.T) {
	itens := []itemSerie{{Texto: "a"}, {Texto: "b"}}
	d := &daemonFalso{resp: func(n int, p pedidoPostar) (map[string]any, error) {
		if n <= 3 { // o item 1 é recusado três vezes por espaço e passa na quarta
			return nil, errors.New("espere 42 s: o modo canal deixa 1m0s entre dois posts diferentes")
		}
		return postado(p), nil
	}}
	var esperas []time.Duration
	var aviso bytes.Buffer
	err := postarSerie(context.Background(), d, cliCanal, cumbia, "s", itens, &bytes.Buffer{}, &aviso,
		func(x time.Duration) { esperas = append(esperas, x) })
	if err != nil {
		t.Fatalf("três esperas deviam bastar: %v", err)
	}
	if len(d.pedidos) != 5 || d.pedidos[0].Chave != d.pedidos[3].Chave {
		t.Fatalf("o item 1 devia ser tentado 4 vezes com a mesma chave, e o 2 uma: %d pedidos", len(d.pedidos))
	}
	for _, x := range esperas[:3] {
		if x < 42*time.Second {
			t.Errorf("esperou %s, o daemon pediu 42 s: %v", x, esperas)
		}
	}
	if aviso.Len() == 0 {
		t.Error("a espera devia ser avisada")
	}
}

// Guarda: a quarta recusa de espaço desiste, e qualquer outra recusa para a série na hora,
// dizendo qual item e por quê, sem postar os que vêm depois.
func TestPostarSerieParaNaRecusa(t *testing.T) {
	itens := []itemSerie{{Texto: "a"}, {Texto: "b"}, {Texto: "c"}}

	t.Run("recusa que não é de espaço", func(t *testing.T) {
		d := &daemonFalso{resp: func(n int, p pedidoPostar) (map[string]any, error) {
			if n == 2 {
				return nil, errors.New("já foram 60 mensagens neste canal na última hora, que é o teto (canalHoraCanal em canais.go)")
			}
			return postado(p), nil
		}}
		var saida bytes.Buffer
		err := postarSerie(context.Background(), d, cliCanal, cumbia, "s", itens, &saida, &bytes.Buffer{}, func(time.Duration) {})
		if err == nil || !strings.Contains(err.Error(), "item 2 de 3") || !strings.Contains(err.Error(), "neste canal") {
			t.Fatalf("o erro devia dizer o item 2 e o porquê: %v", err)
		}
		if len(d.pedidos) != 2 {
			t.Fatalf("depois da recusa nada mais devia sair: %d pedidos", len(d.pedidos))
		}
		if !strings.Contains(saida.String(), `"estado":"parou"`) {
			t.Errorf("a linha do item que parou: %q", saida.String())
		}
	})
	t.Run("espaço que não passa", func(t *testing.T) {
		d := &daemonFalso{resp: func(n int, p pedidoPostar) (map[string]any, error) {
			return nil, errors.New("espere 5 s: o modo canal deixa 1m0s entre dois posts diferentes")
		}}
		var esperas []time.Duration
		err := postarSerie(context.Background(), d, cliCanal, cumbia, "s", itens, &bytes.Buffer{}, &bytes.Buffer{},
			func(x time.Duration) { esperas = append(esperas, x) })
		if err == nil || !strings.Contains(err.Error(), "item 1 de 3") {
			t.Fatalf("esperava desistir no item 1: %v", err)
		}
		if len(d.pedidos) != 1+serieTentativas || len(esperas) != serieTentativas {
			t.Fatalf("esperava %d tentativas e %d esperas, vieram %d e %d", 1+serieTentativas, serieTentativas, len(d.pedidos), len(esperas))
		}
	})
}

// Guarda: só a recusa de espaço é esperada; o resto do que o daemon diz não é.
func TestEsperaDoErro(t *testing.T) {
	if d, ok := esperaDoErro(errors.New("espere 17 s: dentro de uma série o modo canal deixa 3s")); !ok || d != 17*time.Second {
		t.Errorf("espere 17 s: %v %v", d, ok)
	}
	for _, msg := range []string{
		"já foram 4 mensagens neste canal na última hora, que é o teto",
		"este mesmo texto já foi postado neste canal nas últimas 24h0m0s",
		"espere um pouco",
		"espere 0 s: ",
		"",
	} {
		if d, ok := esperaDoErro(errors.New(msg)); ok {
			t.Errorf("%q virou uma espera de %s", msg, d)
		}
	}
}
