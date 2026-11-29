package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

/* O modo destino pelo que ele RECUSA. O cliente do WhatsApp é de mentira: o
   que se confere é o que chegaria a SendMessage, e se chegaria. */

type clienteFalso struct {
	mu        sync.Mutex
	para      []types.JID
	msgs      []*waE2E.Message
	subidas   int
	noCanal   int
	desligado bool
}

func (c *clienteFalso) IsConnected() bool { return !c.desligado }
func (c *clienteFalso) IsLoggedIn() bool  { return !c.desligado }

func (c *clienteFalso) SendMessage(_ context.Context, to types.JID, msg *waE2E.Message, _ ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.para = append(c.para, to)
	c.msgs = append(c.msgs, msg)
	return whatsmeow.SendResponse{ID: types.MessageID(fmt.Sprintf("MSG%d", len(c.para))), Timestamp: time.Now()}, nil
}

func (c *clienteFalso) Upload(context.Context, []byte, whatsmeow.MediaType) (whatsmeow.UploadResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.subidas++
	return whatsmeow.UploadResponse{URL: "https://mmg/x", DirectPath: "/x", MediaKey: []byte{1}, FileLength: 1}, nil
}

func (c *clienteFalso) UploadNewsletter(context.Context, []byte, whatsmeow.MediaType) (whatsmeow.UploadResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.noCanal++
	return whatsmeow.UploadResponse{URL: "https://mmg/n", DirectPath: "/n", Handle: "h", FileLength: 1}, nil
}

const (
	numeroDaConta = "5551900000000"
	numeroSocia   = "5551988887777"
)

// Um modo destino inteiro sobre um banco novo, com a conta pareada em numeroDaConta.
func modoDestino(t *testing.T) (*Destinos, *clienteFalso) {
	t.Helper()
	cli := &clienteFalso{}
	dir := t.TempDir()
	saida, err := pastaDeSaida(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	d := &Destinos{sp: novoSemPrevia(cli, bancoCanal(t)), dir: dir, max: destinosPadrao, anexos: saida,
		eu: func() (types.JID, bool) {
			return jidProprio(&types.JID{User: numeroDaConta, Device: 7, Server: types.DefaultUserServer})
		}}
	// Um relógio que só anda quando o teste manda: o espaço entre posts não espera de verdade.
	agora := time.Now()
	d.sp.agora = func() time.Time { return agora }
	andar = func(x time.Duration) { agora = agora.Add(x) }
	return d, cli
}

// Anda o relógio do último modoDestino criado.
var andar func(time.Duration)

func pedirJSON(t *testing.T, h func(*http.Request) (any, error), corpo any) (map[string]any, error) {
	t.Helper()
	j, _ := json.Marshal(corpo)
	res, err := h(httptest.NewRequest("POST", "/", strings.NewReader(string(j))))
	if err != nil {
		return nil, err
	}
	m, _ := res.(map[string]any)
	return m, nil
}

func registrar(t *testing.T, d *Destinos, apelido, numero string) {
	t.Helper()
	if _, err := pedirJSON(t, d.adicionar, pedidoDestino{Apelido: apelido, Numero: numero}); err != nil {
		t.Fatalf("registrar %s: %v", apelido, err)
	}
}

// Guarda: sem registro não há destinatário. Número solto e apelido que não
// está no registro são recusados, e nada chega ao WhatsApp.
func TestDestinoRecusaQuemNaoEstaRegistrado(t *testing.T) {
	d, cli := modoDestino(t)
	ctx := context.Background()
	for _, alvo := range []string{numeroSocia, "+55 51 98888-7777", "socia", numeroSocia + "@s.whatsapp.net", ""} {
		if _, err := d.sp.postar(ctx, d, pedidoPostar{Destino: alvo, Texto: "oi"}); err == nil {
			t.Errorf("%q passou sem estar no registro", alvo)
		}
	}
	_, err := d.sp.postar(ctx, d, pedidoPostar{Destino: "socia", Texto: "oi"})
	if err == nil || !strings.Contains(err.Error(), "não é um destino registrado") {
		t.Fatalf("a recusa devia dizer que o apelido não está no registro: %v", err)
	}
	if len(cli.para) != 0 {
		t.Fatalf("chegou ao WhatsApp: %v", cli.para)
	}
	// A recusa fica registrada, com o apelido pedido.
	var n int
	d.sp.banco.db.QueryRow(`SELECT COUNT(*) FROM postagens WHERE modo = 'destino' AND apelido = 'socia' AND estado = 'recusado'`).Scan(&n)
	if n != 2 {
		t.Errorf("as duas recusas de \"socia\" deviam deixar duas linhas, deixaram %d", n)
	}
	// O pedido diz UM destino: uma lista nem decodifica.
	if _, err := pedirJSON(t, d.sp.rota(d), map[string]any{"destino": []string{"eu", "socia"}, "texto": "oi"}); err == nil {
		t.Fatal("uma lista de destinos passou")
	}
}

// Guarda: o registrado recebe, pelo jid de pessoa, e o envio fica em postagens e em mensagens.
func TestDestinoRegistradoRecebe(t *testing.T) {
	d, cli := modoDestino(t)
	registrar(t, d, "Socia", "+55 51 98888-7777")
	res, err := d.sp.postar(context.Background(), d, pedidoPostar{Destino: "socia", Texto: "a peça de hoje"})
	if err != nil {
		t.Fatal(err)
	}
	if len(cli.para) != 1 || cli.para[0].String() != numeroSocia+"@s.whatsapp.net" {
		t.Fatalf("foi para %v", cli.para)
	}
	if res["destino"] != "socia" || res["id"] != "MSG1" {
		t.Fatalf("resposta: %v", res)
	}
	var modo, apelido string
	d.sp.banco.db.QueryRow(`SELECT modo, apelido FROM postagens WHERE msg_id = 'MSG1' AND estado = 'postado'`).Scan(&modo, &apelido)
	if modo != "destino" || apelido != "socia" {
		t.Errorf("postagem: modo %q apelido %q", modo, apelido)
	}
	if ms, _ := d.sp.banco.ListarMensagens(context.Background(), numeroSocia+"@s.whatsapp.net", "", time.Time{}, time.Time{}, 5); len(ms) != 1 || !ms[0].DeMim {
		t.Errorf("o que saiu devia entrar em mensagens: %+v", ms)
	}
}

// Guarda: `eu` é a conversa da própria conta, lida da sessão na hora, sem o aparelho.
func TestDestinoEuEOProprioJid(t *testing.T) {
	d, cli := modoDestino(t)
	registrar(t, d, "eu", "eu")
	if _, err := d.sp.postar(context.Background(), d, pedidoPostar{Destino: "eu", Texto: "story de hoje"}); err != nil {
		t.Fatal(err)
	}
	if len(cli.para) != 1 || cli.para[0] != types.NewJID(numeroDaConta, types.DefaultUserServer) {
		t.Fatalf("`eu` foi para %v, esperava %s@s.whatsapp.net", cli.para, numeroDaConta)
	}
	// O registro guarda `eu`, não o número: outro pareamento leva o `eu` junto.
	var numero string
	d.sp.banco.db.QueryRow(`SELECT numero FROM destinos WHERE apelido = 'eu'`).Scan(&numero)
	if numero != destinoEu {
		t.Errorf("o registro guardou %q", numero)
	}
	// Sem sessão pareada, `eu` não tem para onde ir.
	d.eu = func() (types.JID, bool) { return jidProprio(nil) }
	if _, err := d.sp.postar(context.Background(), d, pedidoPostar{Destino: "eu", Texto: "outra"}); err == nil {
		t.Fatal("`eu` sem sessão passou")
	}
}

// Guarda: o nao-contatar ganha, no registro e no envio — mesmo de quem já estava registrado.
func TestDestinoNaoContatarGanha(t *testing.T) {
	d, cli := modoDestino(t)
	registrar(t, d, "socia", numeroSocia)
	os.WriteFile(filepath.Join(d.dir, arquivoSilencio), []byte(numeroSocia+" · pediu em 28/11\n5551977776666\n"), 0o600)

	_, err := d.sp.postar(context.Background(), d, pedidoPostar{Destino: "socia", Texto: "oi"})
	if err == nil || !strings.Contains(err.Error(), "não contatar") {
		t.Fatalf("o envio para quem está no nao-contatar devia ser recusado: %v", err)
	}
	if len(cli.para) != 0 {
		t.Fatal("chegou ao WhatsApp")
	}
	if _, err := pedirJSON(t, d.adicionar, pedidoDestino{Apelido: "outro", Numero: "5551977776666"}); err == nil {
		t.Fatal("o registro aceitou quem está no nao-contatar")
	}
	// A outra forma do mesmo celular, sem o nono dígito, também é barrada.
	if _, err := pedirJSON(t, d.adicionar, pedidoDestino{Apelido: "antigo", Numero: "555188887777"}); err == nil {
		t.Fatal("o registro aceitou a forma sem o nono dígito de quem está no nao-contatar")
	}
	// O `eu` também: a lista vale para a própria conta.
	registrar(t, d, "eu", "eu")
	os.WriteFile(filepath.Join(d.dir, arquivoSilencio), []byte(numeroDaConta+"\n"), 0o600)
	if _, err := d.sp.postar(context.Background(), d, pedidoPostar{Destino: "eu", Texto: "oi"}); err == nil {
		t.Fatal("`eu` passou estando no nao-contatar")
	}
}

// Guarda: a mesma chave devolve o que já saiu, sem mandar de novo.
func TestDestinoChaveIdempotente(t *testing.T) {
	d, cli := modoDestino(t)
	registrar(t, d, "eu", "eu")
	p := pedidoPostar{Destino: "eu", Texto: "https://exemplo.com/peca", Chave: "story-29-02"}
	primeira, err := d.sp.postar(context.Background(), d, p)
	if err != nil {
		t.Fatal(err)
	}
	segunda, err := d.sp.postar(context.Background(), d, p)
	if err != nil {
		t.Fatalf("a repetição da chave foi recusada: %v", err)
	}
	if len(cli.para) != 1 {
		t.Fatalf("a chave repetida mandou de novo: %d envios", len(cli.para))
	}
	if segunda["repetida"] != true || segunda["id"] != primeira["id"] {
		t.Fatalf("a repetição devia devolver o envio que saiu: %v e %v", primeira, segunda)
	}
}

// Guarda: os tetos por destino, por hora e por dia, e o espaço entre mensagens.
func TestDestinoTetos(t *testing.T) {
	ctx := context.Background()
	agora := time.Now()
	socia := numeroSocia + "@s.whatsapp.net"
	gravar := func(b *Banco, alvo, texto, serie string, em time.Time) {
		t.Helper()
		_, err := b.db.Exec(`INSERT INTO postagens (canal, texto, serie, estado, em, msg_id, modo) VALUES (?, ?, ?, 'postado', ?, 'x', 'destino')`,
			alvo, texto, nulo(serie), em.Unix())
		if err != nil {
			t.Fatal(err)
		}
	}

	t.Run("espaço entre posts, e o curto dentro da série", func(t *testing.T) {
		b := bancoCanal(t)
		gravar(b, socia, "a", "story-29", agora.Add(-10*time.Second))
		if err := b.cabe(ctx, &regrasDestino, socia, "b", "", agora); err == nil || !strings.Contains(err.Error(), "espere") {
			t.Fatalf("esperava o espaço de %s: %v", destinoEspaco, err)
		}
		if err := b.cabe(ctx, &regrasDestino, socia, "b", "story-29", agora); err != nil {
			t.Fatalf("a mensagem seguinte da mesma série foi recusada: %v", err)
		}
	})
	t.Run("por destino por hora", func(t *testing.T) {
		b := bancoCanal(t)
		for i := 0; i < destinoHoraDestino; i++ {
			gravar(b, socia, fmt.Sprintf("h%d", i), "s", agora.Add(-time.Duration(3000-i*60)*time.Second))
		}
		err := b.cabe(ctx, &regrasDestino, socia, "mais uma", "s", agora)
		if err == nil || !strings.Contains(err.Error(), "neste destino na última hora") || !strings.Contains(err.Error(), "destinoHoraDestino") {
			t.Fatalf("esperava o teto por destino por hora: %v", err)
		}
		if err := b.cabe(ctx, &regrasDestino, "5551911112222@s.whatsapp.net", "outro", "", agora); err != nil {
			t.Fatalf("outro destino foi barrado pelo teto do primeiro: %v", err)
		}
	})
	t.Run("por destino por dia", func(t *testing.T) {
		b := bancoCanal(t)
		for i := 0; i < destinoDiaDestino; i++ {
			gravar(b, socia, fmt.Sprintf("d%d", i), "", agora.Add(-2*time.Hour-time.Duration(i)*20*time.Minute))
		}
		err := b.cabe(ctx, &regrasDestino, socia, "mais uma", "", agora)
		if err == nil || !strings.Contains(err.Error(), "24 h") || !strings.Contains(err.Error(), "destinoDiaDestino") {
			t.Fatalf("esperava o teto por destino por dia: %v", err)
		}
	})
	t.Run("o mesmo texto, logo depois", func(t *testing.T) {
		b := bancoCanal(t)
		gravar(b, socia, "https://exemplo.com/peca", "", agora.Add(-2*time.Minute))
		if err := b.cabe(ctx, &regrasDestino, socia, "https://exemplo.com/peca", "", agora); err == nil {
			t.Fatal("o mesmo texto passou dois minutos depois")
		}
		b2 := bancoCanal(t)
		gravar(b2, socia, "https://exemplo.com/peca", "", agora.Add(-destinoRepeteJanela-time.Minute))
		if err := b2.cabe(ctx, &regrasDestino, socia, "https://exemplo.com/peca", "", agora); err != nil {
			t.Fatalf("passada a janela, o mesmo link devia sair: %v", err)
		}
	})
	t.Run("os modos não gastam o teto um do outro", func(t *testing.T) {
		b := bancoCanal(t)
		gravar(b, socia, "a", "", agora.Add(-5*time.Second))
		if err := b.CabeNoCanal(ctx, cumbia, "post", "", agora); err != nil {
			t.Fatalf("um envio a destino barrou o canal: %v", err)
		}
		b2 := bancoCanal(t)
		postadaEm(t, b2, cumbia, "post", agora.Add(-5*time.Second))
		if err := b2.cabe(ctx, &regrasDestino, socia, "b", "", agora); err != nil {
			t.Fatalf("um post no canal barrou o destino: %v", err)
		}
	})
	t.Run("pelo motor, a recusa não chega ao WhatsApp", func(t *testing.T) {
		d, cli := modoDestino(t)
		registrar(t, d, "eu", "eu")
		if _, err := d.sp.postar(ctx, d, pedidoPostar{Destino: "eu", Texto: "primeira"}); err != nil {
			t.Fatal(err)
		}
		if _, err := d.sp.postar(ctx, d, pedidoPostar{Destino: "eu", Texto: "segunda"}); err == nil {
			t.Fatal("a segunda, sem série e sem esperar, passou")
		}
		if len(cli.para) != 1 {
			t.Fatalf("%d envios, esperava 1", len(cli.para))
		}
	})
}

// Guarda: o registro tem teto, configurável dentro de um teto que não se configura.
func TestDestinoTetoDoRegistro(t *testing.T) {
	d, _ := modoDestino(t)
	for i := 0; i < destinosPadrao; i++ {
		registrar(t, d, fmt.Sprintf("p%d", i), fmt.Sprintf("55519111100%02d", i))
	}
	if _, err := pedirJSON(t, d.adicionar, pedidoDestino{Apelido: "sexto", Numero: "5551911119999"}); err == nil ||
		!strings.Contains(err.Error(), "teto") {
		t.Fatalf("o sexto destino passou do teto padrão: %v", err)
	}
	// Um número, um apelido; um apelido, um número.
	if _, err := pedirJSON(t, d.adicionar, pedidoDestino{Apelido: "p0", Numero: "5551911119999"}); err == nil {
		t.Error("o apelido repetido passou")
	}
	if _, err := pedirJSON(t, d.adicionar, pedidoDestino{Apelido: "outro", Numero: "5551911110000"}); err == nil {
		t.Error("o número repetido passou")
	}
	// O daemon que sobe com teto menor do que o registro tem não manda para ninguém.
	d.max = 3
	if _, err := d.sp.postar(context.Background(), d, pedidoPostar{Destino: "p0", Texto: "oi"}); err == nil ||
		!strings.Contains(err.Error(), "--destinos-max") {
		t.Fatalf("com o registro acima do teto, o envio devia parar: %v", err)
	}
	// Removido o excesso, volta.
	for _, a := range []string{"p3", "p4"} {
		if _, err := pedirJSON(t, d.remover, pedidoDestino{Apelido: a}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.sp.postar(context.Background(), d, pedidoPostar{Destino: "p0", Texto: "oi"}); err != nil {
		t.Fatalf("de volta ao teto, o envio devia sair: %v", err)
	}
	if _, err := pedirJSON(t, d.remover, pedidoDestino{Apelido: "p4"}); err == nil {
		t.Error("remover o que não está no registro devia dizer")
	}

	for n, ok := range map[int]bool{0: true, 1: true, 5: true, destinosTeto: true, destinosTeto + 1: false, -1: false} {
		if _, err := tetoDeDestinos(n); (err == nil) != ok {
			t.Errorf("tetoDeDestinos(%d): %v", n, err)
		}
	}
}

// Guarda: o que o registro aceita. Só pessoa, por número com DDI, ou `eu`.
func TestDestinoApelidoENumero(t *testing.T) {
	for _, a := range []string{"eu", "Socia", "mae-2", "equipe_social"} {
		if _, err := apelidoValido(a); err != nil {
			t.Errorf("apelido %q recusado: %v", a, err)
		}
	}
	for _, a := range []string{"", "5551999998888", "+55 51 9999", "2socia", "sócia", "a b", strings.Repeat("a", 33)} {
		if _, err := apelidoValido(a); err == nil {
			t.Errorf("apelido %q passou", a)
		}
	}
	for entrada, esperado := range map[string]string{"eu": "eu", "EU": "eu", "+55 (51) 98888-7777": numeroSocia, numeroSocia: numeroSocia} {
		if n, err := numeroDeDestino(entrada); err != nil || n != esperado {
			t.Errorf("número %q: %q %v", entrada, n, err)
		}
	}
	for _, n := range []string{"120363012345678901@g.us", "123@newsletter", "status@broadcast", numeroSocia + "@s.whatsapp.net", "abc", "123", "todos"} {
		if _, err := numeroDeDestino(n); err == nil {
			t.Errorf("%q passou como número de destino", n)
		}
	}
}

// Guarda: o modo vem desligado. Sem --destinos, nenhuma rota do modo existe —
// nem a de mandar, nem as do registro.
func TestDestinoDesligadoPorPadrao(t *testing.T) {
	o, err := lerOpcoesServir(nil)
	if err != nil || o.destinos || o.canais {
		t.Fatalf("sem argumento: %+v %v", o, err)
	}
	if o, err := lerOpcoesServir([]string{"--destinos", "--destinos-max", "3"}); err != nil || !o.destinos || o.destinosMax != 3 {
		t.Fatalf("--destinos --destinos-max 3: %+v %v", o, err)
	}
	if o, err := lerOpcoesServir([]string{"--destinos"}); err != nil || o.destinosMax != destinosPadrao {
		t.Fatalf("--destinos sem teto: %+v %v", o, err)
	}
	for _, args := range [][]string{{"--destinos-max", "3"}, {"--destinos", "--destinos-max", "50"}, {"--destinos", "--destinos-max", "x"},
		{"--destinos", "--destinos-max"}, {"--destinos-anexos", "/tmp/saida"}, {"--destinos", "--destinos-anexos"}} {
		if _, err := lerOpcoesServir(args); err == nil {
			t.Errorf("%v passou", args)
		}
	}

	rotas := []string{"/destino/enviar", "/destino/adicionar", "/destino/listar", "/destino/remover"}
	for _, ligado := range []bool{false, true} {
		srv, _ := eloDeTeste(t, t.TempDir(), opcoesServir{destinos: ligado, destinosMax: destinosPadrao})
		for _, r := range rotas {
			req, _ := http.NewRequest("POST", srv.URL+r, strings.NewReader(`{}`))
			req.Header.Set("X-Elo", "segredo")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if !ligado && resp.StatusCode != http.StatusNotFound {
				t.Errorf("desligado, %s respondeu %d", r, resp.StatusCode)
			}
			if ligado && resp.StatusCode == http.StatusNotFound {
				t.Errorf("ligado, %s não existe", r)
			}
		}
	}
}

// Um elo de verdade, com o cliente de mentira, num httptest; e o elo.json e a
// batida no diretório, como o `serve` deixaria para o `mcp` achar.
func eloDeTeste(t *testing.T, dir string, o opcoesServir) (*httptest.Server, *Banco) {
	t.Helper()
	b, err := AbrirBanco(filepath.Join(dir, "mensagens.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Fechar() })
	e := &Elo{banco: b, dir: dir, segredo: "segredo", previas: map[string]previa{}}
	if o.destinos {
		pasta, err := pastaDeSaida(dir, "")
		if err != nil {
			t.Fatal(err)
		}
		o.destinosAnexos = pasta
	}
	sp := novoSemPrevia(&clienteFalso{}, b)
	eu := func() (types.JID, bool) {
		return jidProprio(&types.JID{User: numeroDaConta, Server: types.DefaultUserServer})
	}
	srv := httptest.NewServer(e.rotas(o, nil, sp, eu))
	t.Cleanup(srv.Close)
	_, porta, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	os.WriteFile(filepath.Join(dir, "elo.json"), []byte(`{"porta": `+porta+`, "segredo": "segredo"}`), 0o600)
	b.Anotar(context.Background(), "batida", "1")
	return srv, b
}

// Guarda: a série do modo destino vai pela rota do destino, com o apelido e a chave em cada item.
func TestSerieDoDestino(t *testing.T) {
	itens := []itemSerie{{Imagem: "/tmp/story.jpg"}, {Texto: "https://exemplo.com/peca"}}
	d := &daemonFalso{resp: func(_ int, p pedidoPostar) (map[string]any, error) { return postado(p), nil }}
	if err := postarSerie(context.Background(), d, cliDestino, "eu", "story-29", itens,
		&strings.Builder{}, &strings.Builder{}, func(time.Duration) {}); err != nil {
		t.Fatal(err)
	}
	for i, p := range d.pedidos {
		if d.rotas[i] != "/destino/enviar" || p.Destino != "eu" || p.Canal != "" || p.Chave != chaveDoItem("story-29", i+1) {
			t.Errorf("item %d: %s %+v", i+1, d.rotas[i], p)
		}
	}
	if err := cliDestino.semModo(fmt.Errorf("o daemon devolveu 404 Not Found")); err == nil || !strings.Contains(err.Error(), "--destinos") {
		t.Errorf("404 devia dizer como ligar o modo: %v", err)
	}
	// Documento só no destino, e conferido antes do primeiro item.
	if _, err := parseSerie([]byte(`[{"documento": "/tmp/a.pdf"}]`), &regrasCanal); err == nil {
		t.Error("documento passou numa série de canal")
	}
	if _, err := parseSerie([]byte(`[{"documento": "/tmp/a.pdf", "texto": "o cardápio"}]`), &regrasDestino); err != nil {
		t.Errorf("documento numa série de destino: %v", err)
	}
}

// Guarda: a lista que existe e não se lê barra, em vez de deixar passar.
func TestNaoContatarFalhaFechada(t *testing.T) {
	quem := jid(t, numeroSocia+"@s.whatsapp.net")
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, arquivoSilencio), 0o700) // existe, e não se lê como arquivo
	if calou, motivo := pediuSilencioEm(dir, quem); !calou || !strings.Contains(motivo, "não consegui ler") {
		t.Errorf("a lista ilegível deixou passar: %v %q", calou, motivo)
	}
	dir = t.TempDir()
	os.WriteFile(filepath.Join(dir, arquivoSilencio), []byte(strings.Repeat("x", 2<<20)+"\n"+numeroSocia+"\n"), 0o600)
	if calou, _ := pediuSilencioEm(dir, quem); !calou {
		t.Error("uma linha gigante antes do número deixou o número passar")
	}
	for n, esperado := range map[string][]string{
		"5551999998888": {"5551999998888", "555199998888"},
		"555199998888":  {"555199998888", "5551999998888"},
		"551133334444":  {"551133334444"}, // fixo: não tem nono dígito
		"14155550100":   {"14155550100"},
		"55":            {"55"}, // curto demais: sem as duas formas, e sem pânico
		"551":           {"551"},
		"5551":          {"5551"},
	} {
		if v := variantesDoNumero(n); strings.Join(v, ",") != strings.Join(esperado, ",") {
			t.Errorf("variantes de %s: %v", n, v)
		}
	}
}

// Guarda: trocar os destinos do registro não aumenta quem recebe — o teto vale
// para as pessoas alcançadas em 24 h, e remover não apaga quem já recebeu.
func TestDestinoRodizioNaoAumentaQuemRecebe(t *testing.T) {
	d, cli := modoDestino(t)
	d.max = 2
	ctx := context.Background()
	registrar(t, d, "a", "5551911110001")
	registrar(t, d, "b", "5551911110002")
	manda := func(apelido string) error {
		andar(destinoEspaco + time.Second)
		_, err := d.sp.postar(ctx, d, pedidoPostar{Destino: apelido, Texto: "peça " + apelido + fmt.Sprint(len(cli.para))})
		return err
	}
	if err := manda("a"); err != nil {
		t.Fatal(err)
	}
	if err := manda("b"); err != nil {
		t.Fatal(err)
	}
	pedirJSON(t, d.remover, pedidoDestino{Apelido: "a"})
	registrar(t, d, "c", "5551911110003")
	err := manda("c")
	if err == nil || !strings.Contains(err.Error(), "pessoas diferentes") {
		t.Fatalf("o terceiro, depois de tirar o primeiro, devia ser recusado: %v", err)
	}
	if err := manda("b"); err != nil {
		t.Fatalf("quem já recebeu nas 24 h segue recebendo: %v", err)
	}
	andar(24 * time.Hour)
	if err := manda("c"); err != nil {
		t.Fatalf("passadas 24 h, o terceiro devia receber: %v", err)
	}
	if len(cli.para) != 4 {
		t.Fatalf("%d envios, esperava 4", len(cli.para))
	}
}

// Guarda: anexo do modo destino só sai da pasta de saída — nunca a sessão, nem
// arquivo de fora, nem por link, nem oculto.
func TestDestinoAnexoSoDaPastaDeSaida(t *testing.T) {
	d, cli := modoDestino(t)
	registrar(t, d, "eu", "eu")
	png := []byte("\x89PNG\r\n\x1a\n0000")
	dentro := filepath.Join(d.anexos, "story.png")
	os.WriteFile(dentro, png, 0o600)
	fora := filepath.Join(t.TempDir(), "fora.png")
	os.WriteFile(fora, png, 0o600)
	sessao := filepath.Join(d.dir, "sessao.db")
	os.WriteFile(sessao, []byte("SQLite format 3\x00 as chaves"), 0o600)
	link := filepath.Join(d.anexos, "atalho.pdf")
	os.Symlink(sessao, link)
	os.Mkdir(filepath.Join(d.anexos, ".escondida"), 0o700)
	oculto := filepath.Join(d.anexos, ".escondida", "a.png")
	os.WriteFile(oculto, png, 0o600)

	for nome, p := range map[string]pedidoPostar{
		"a sessão":         {Documento: sessao},
		"um link para ela": {Documento: link},
		"fora da pasta":    {Imagem: fora},
		"pasta oculta":     {Imagem: oculto},
		"caminho relativo": {Imagem: "saida/story.png"},
	} {
		p.Destino = "eu"
		andar(destinoEspaco + time.Second)
		if _, err := d.sp.postar(context.Background(), d, p); err == nil {
			t.Errorf("%s: o anexo saiu", nome)
		}
	}
	if cli.subidas != 0 || len(cli.para) != 0 {
		t.Fatalf("algo subiu ou saiu: %d subidas, %d envios", cli.subidas, len(cli.para))
	}
	if _, err := d.sp.postar(context.Background(), d, pedidoPostar{Destino: "eu", Imagem: dentro}); err != nil {
		t.Fatalf("a imagem da pasta de saída foi recusada: %v", err)
	}
	if cli.subidas != 1 || cli.msgs[0].GetImageMessage() == nil {
		t.Fatalf("a imagem devia ter subido e saído: %d subidas", cli.subidas)
	}

	// Um arquivo trocado entre a conferência e a leitura não é lido.
	if _, err := lerArquivo("imagem", dentro, imagemMax, t.TempDir()); err == nil {
		t.Error("um arquivo que não mora na pasta foi lido")
	}
	if _, err := lerArquivo("imagem", dentro, imagemMax, d.anexos); err != nil {
		t.Errorf("o arquivo da pasta devia ser lido: %v", err)
	}

	// A série confere a pasta antes do primeiro item: o item 2 de fora para tudo.
	if err := anexosNaPasta([]itemSerie{{Imagem: dentro}, {Imagem: fora}}, d.anexos); err == nil || !strings.Contains(err.Error(), "item 2") {
		t.Errorf("a série devia parar antes de mandar, no item 2: %v", err)
	}
	if err := anexosNaPasta([]itemSerie{{Imagem: dentro}, {Texto: "https://exemplo.com"}}, d.anexos); err != nil {
		t.Errorf("a série de dentro da pasta: %v", err)
	}

	// A pasta de saída nunca contém o diretório da ponte.
	if _, err := pastaDeSaida(d.dir, filepath.Dir(d.dir)); err == nil {
		t.Error("uma pasta de saída acima do diretório da ponte passou")
	}
	if _, err := pastaDeSaida(d.dir, d.dir); err == nil {
		t.Error("o próprio diretório da ponte passou como pasta de saída")
	}
}

// Guarda: o registro guarda o número como o WhatsApp o conhece, recusa quem
// não tem WhatsApp, e manda registrar o próprio número como `eu`.
func TestDestinoNumeroComoOWhatsAppConhece(t *testing.T) {
	d, _ := modoDestino(t)
	d.consultar = func(_ context.Context, n string) (string, bool, error) {
		switch n {
		case "5551911112222":
			return "555111112222", true, nil // conta antiga, sem o nono dígito
		case "5551933334444":
			return "", false, nil
		}
		return n, true, nil
	}
	res, err := pedirJSON(t, d.adicionar, pedidoDestino{Apelido: "antiga", Numero: "5551911112222"})
	if err != nil || res["numero"] != "555111112222" || !strings.Contains(fmt.Sprint(res["aviso"]), "555111112222") {
		t.Fatalf("o número devia ficar na forma do WhatsApp, com aviso: %v %v", res, err)
	}
	if _, err := pedirJSON(t, d.adicionar, pedidoDestino{Apelido: "outra", Numero: "5551911112222"}); err == nil {
		t.Error("o mesmo celular, na outra forma, entrou duas vezes")
	}
	if _, err := pedirJSON(t, d.adicionar, pedidoDestino{Apelido: "ninguem", Numero: "5551933334444"}); err == nil {
		t.Error("um número sem WhatsApp entrou")
	}
	if _, err := pedirJSON(t, d.adicionar, pedidoDestino{Apelido: "eu2", Numero: numeroDaConta}); err == nil ||
		!strings.Contains(err.Error(), "`eu`") {
		t.Errorf("o número da conta devia ser mandado para `eu`: %v", err)
	}
}

// Guarda: os tetos somados dos destinos, por hora e por dia.
func TestDestinoTetosSomados(t *testing.T) {
	ctx := context.Background()
	agora := time.Now()
	b := bancoCanal(t)
	for i := 0; i < destinoHoraTotal; i++ {
		alvo := fmt.Sprintf("55519111%05d@s.whatsapp.net", i%5)
		b.db.Exec(`INSERT INTO postagens (canal, texto, estado, em, msg_id, modo) VALUES (?, ?, 'postado', ?, 'x', 'destino')`,
			alvo, fmt.Sprint(i), agora.Add(-time.Duration(3500-i*60)*time.Second).Unix())
	}
	err := b.cabe(ctx, &regrasDestino, "5551999990000@s.whatsapp.net", "nova", "", agora)
	if err == nil || !strings.Contains(err.Error(), "destinoHoraTotal") {
		t.Fatalf("esperava o teto somado da hora: %v", err)
	}
	b2 := bancoCanal(t)
	for i := 0; i < destinoDiaTotal; i++ {
		alvo := fmt.Sprintf("55519111%05d@s.whatsapp.net", i%5)
		b2.db.Exec(`INSERT INTO postagens (canal, texto, estado, em, msg_id, modo) VALUES (?, ?, 'postado', ?, 'x', 'destino')`,
			alvo, fmt.Sprint(i), agora.Add(-2*time.Hour-time.Duration(i)*8*time.Minute).Unix())
	}
	err = b2.cabe(ctx, &regrasDestino, "5551999990000@s.whatsapp.net", "nova", "", agora)
	if err == nil || !strings.Contains(err.Error(), "destinoDiaTotal") {
		t.Fatalf("esperava o teto somado do dia: %v", err)
	}
}
