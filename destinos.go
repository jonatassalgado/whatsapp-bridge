package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/types"
)

/* O MODO DESTINO: destinos confiáveis. Para quem quer receber no próprio
   WhatsApp, ou no de poucas pessoas escolhidas, o que um agendador ou um
   agente produz — a peça pronta para ver, tocar e repassar —, sem ninguém
   olhando. O modo conversa não serve (cada mensagem pede uma prévia vista por
   gente), e o modo canal não serve (canal é público).

   O CONSENTIMENTO é ligar o modo. Ele vem DESLIGADO, como o modo canal: sem
   `serve --destinos`, nenhuma das rotas existe — nem a de mandar, nem as do
   registro —, e nem a CLI nem o MCP conseguem fazer nada com destino. Quem
   sobe o daemon com a flag está dizendo que, nesta máquina, o agente pode
   manter uma lista CURTA de destinos e mandar para eles sem prévia. Ligado, o
   agente registra, lista e remove destinos pelo MCP ou pela CLI, sem pedir.

   O que continua impossível é o disparo para gente:

     · não existe destinatário livre no envio: o pedido traz um APELIDO, nunca
       um número, e um apelido que não está no registro é recusado;
     · um apelido por chamada, como no modo conversa: não há lista no pedido;
     · o registro tem teto: `destinosPadrao` (5), ajustável no `serve` com
       --destinos-max até `destinosTeto` (20). 5 é menos do que as 6 conversas
       distintas por hora que o modo conversa já chama de lote (ponte.go), com
       prévia e tudo: mesmo que todos os destinos recebam na mesma hora, o modo
       destino alcança menos gente do que uma pessoa atendendo à mão. Um registro
       de centenas seria uma lista de transmissão por outro nome, e por isso o
       teto do teto não se configura;
     · os tetos por destino, por hora e por dia, e o espaço entre mensagens,
       contados do banco, como no modo canal;
     · o `nao-contatar.txt` ganha sempre: o número que está lá é recusado no
       registro e no envio, mesmo que tenha sido registrado antes;
     · grupo, canal e lista de transmissão não têm como entrar: o registro só
       aceita número de telefone (ou `eu`), e o jid é sempre de pessoa.

   `eu` é a conversa da própria conta consigo mesma («Mensagem para mim»). O
   número não é gravado: o daemon o lê da sessão na hora de mandar, e um
   pareamento novo, com outro número, leva o `eu` junto. */

const (
	destinosPadrao      = 5                // destinos no registro, sem --destinos-max: abaixo das 6 conversas que fazem lote (distintosHora)
	destinosTeto        = 20               // o máximo que --destinos-max aceita
	destinoEspaco       = 60 * time.Second // entre dois posts diferentes, ou duas mensagens sem série
	destinoEspacoSerie  = 3 * time.Second  // entre duas mensagens da mesma série, para o mesmo destino
	destinoHoraDestino  = 20               // mensagens por destino por hora
	destinoDiaDestino   = 60               // mensagens por destino em 24 h
	destinoHoraTotal    = 40               // mensagens por hora, somando os destinos
	destinoDiaTotal     = 150              // mensagens em 24 h, somando os destinos
	destinoRepeteJanela = 10 * time.Minute // o mesmo texto para o mesmo destino: é laço de script, não decisão
)

var regrasDestino = regrasSemPrevia{
	modo: "destino", plural: "destinos", arquivo: "destinos.go",
	espaco: destinoEspaco, espacoSerie: destinoEspacoSerie,
	horaAlvo: destinoHoraDestino, diaAlvo: destinoDiaDestino,
	horaTotal: destinoHoraTotal, diaTotal: destinoDiaTotal,
	repete:    destinoRepeteJanela,
	documento: true, conversa: true,
}

// `eu`: o número da própria conta, como o registro guarda.
const destinoEu = "eu"

type Destinos struct {
	sp  *SemPrevia
	dir string // onde mora o nao-contatar.txt
	max int    // o teto do registro: --destinos-max, ou destinosPadrao
	// O jid da própria conta, lido da sessão na hora: falso enquanto não pareou.
	eu func() (types.JID, bool)
}

// As rotas do modo, todas atrás da flag: sem --destinos, nem o registro existe.
func (d *Destinos) rotas(mux *http.ServeMux, rota func(func(*http.Request) (any, error)) http.HandlerFunc) {
	mux.HandleFunc("/destino/enviar", rota(d.sp.rota(d)))
	mux.HandleFunc("/destino/adicionar", rota(d.adicionar))
	mux.HandleFunc("/destino/listar", rota(d.listar))
	mux.HandleFunc("/destino/remover", rota(d.remover))
}

func (d *Destinos) regras() *regrasSemPrevia { return &regrasDestino }

func (d *Destinos) alvo(ctx context.Context, p *pedidoPostar) (alvoSemPrevia, error) {
	apelido, err := apelidoValido(p.Destino)
	if err != nil {
		return alvoSemPrevia{}, err
	}
	a := alvoSemPrevia{apelido: apelido, nome: apelido}
	// O registro só cresce pela rota de adicionar, que para no teto. Um banco
	// com mais do que isso foi mexido à mão, ou o daemon subiu com um teto menor
	// que o de antes: o modo para inteiro, em vez de escolher quais valem.
	n, err := d.sp.banco.contarDestinos(ctx)
	if err != nil {
		return a, err
	}
	if n > d.max {
		return a, fmt.Errorf("há %d destinos no registro, e o teto deste daemon é %d (--destinos-max): "+
			"o modo destino não manda nada até sobrarem %d — `whatsapp-bridge destino remover <apelido>`",
			n, d.max, d.max)
	}
	reg, ok, err := d.sp.banco.destino(ctx, apelido)
	if err != nil {
		return a, err
	}
	if !ok {
		return a, fmt.Errorf("%q não é um destino registrado. O modo destino só manda para um apelido "+
			"do registro: `destino listar` mostra os que existem, e `destino adicionar <apelido> <número | eu>` "+
			"registra um novo", apelido)
	}
	jid, err := d.jidDe(reg.numero)
	if err != nil {
		return a, err
	}
	a.jid = jid
	if calou, motivo := pediuSilencioEm(d.dir, jid); calou {
		return a, erroSilencio("o destino "+apelido, motivo)
	}
	a.resposta = map[string]any{"destino": apelido, "conversa": jid.String()}
	return a, nil
}

// Nada a conferir com rede: quem recebe já foi decidido no registro.
func (d *Destinos) autorizar(context.Context, *alvoSemPrevia) error { return nil }

func (d *Destinos) jidDe(numero string) (types.JID, error) {
	if numero == destinoEu {
		jid, ok := d.eu()
		if !ok {
			return types.JID{}, fmt.Errorf("o destino é `eu`, mas a sessão ainda não tem número: pareie a ponte primeiro")
		}
		return jid, nil
	}
	return types.NewJID(numero, types.DefaultUserServer), nil
}

// O jid da conta, sem o aparelho: a conversa «Mensagem para mim».
func jidProprio(id *types.JID) (types.JID, bool) {
	if id == nil || id.User == "" {
		return types.JID{}, false
	}
	return types.NewJID(id.User, types.DefaultUserServer), true
}

// -- o que o registro aceita ------------------------------------------------

// -- o registro, pelo elo ------------------------------------------------------

type pedidoDestino struct {
	Apelido string `json:"apelido"`
	Numero  string `json:"numero,omitempty"`
	Origem  string `json:"origem,omitempty"` // quem pediu: "cli" ou "mcp", para a auditoria
}

func lerPedidoDestino(r *http.Request) (pedidoDestino, error) {
	var p pedidoDestino
	err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&p)
	return p, err
}

func (d *Destinos) adicionar(r *http.Request) (any, error) {
	p, err := lerPedidoDestino(r)
	if err != nil {
		return nil, err
	}
	ctx := r.Context()
	apelido, err := apelidoValido(p.Apelido)
	if err != nil {
		return nil, err
	}
	numero, err := numeroDeDestino(p.Numero)
	if err != nil {
		return nil, err
	}
	// O nao-contatar ganha já no registro: não se guarda quem pediu silêncio.
	// O `eu` só se confere se a sessão já tem número; no envio ele é conferido
	// de novo, de todo jeito.
	var jid types.JID
	if numero == destinoEu {
		jid, _ = d.eu()
	} else {
		jid = types.NewJID(numero, types.DefaultUserServer)
	}
	if !jid.IsEmpty() {
		if calou, motivo := pediuSilencioEm(d.dir, jid); calou {
			return nil, erroSilencio(numero, motivo)
		}
	}
	d.sp.mu.Lock() // o registro e o envio não se cruzam: o envio conta o registro
	err = d.sp.banco.gravarDestino(ctx, apelido, numero, ou(p.Origem, "cli"), d.max, time.Now())
	d.sp.mu.Unlock()
	if err != nil {
		return nil, err
	}
	out := map[string]any{"apelido": apelido, "numero": numero, "teto": d.max}
	if !jid.IsEmpty() {
		out["conversa"] = jid.String()
		if n := d.sp.banco.NomeDe(ctx, jid.String()); n != "" {
			out["nome"] = n
		}
		// O 463 (ponte.go): sem conversa nenhuma, o WhatsApp recusa o envio.
		// Não é motivo para não registrar — a conversa pode nascer amanhã —, mas
		// quem registra precisa saber hoje.
		if numero != destinoEu && d.sp.banco.ConversaVirgem(ctx, jid.String()) {
			out["aviso"] = "não existe conversa com este número neste WhatsApp: até alguém mandar a primeira " +
				"mensagem pelo aplicativo do celular, o WhatsApp recusa o envio (erro 463)"
		}
	}
	return out, nil
}

func (d *Destinos) listar(r *http.Request) (any, error) {
	ds, err := d.sp.banco.listarDestinos(r.Context())
	if err != nil {
		return nil, err
	}
	lista := []map[string]any{}
	for _, x := range ds {
		item := map[string]any{"apelido": x.apelido, "numero": x.numero, "desde": x.em.Unix(), "origem": x.origem}
		if jid, err := d.jidDe(x.numero); err == nil {
			item["conversa"] = jid.String()
			if n := d.sp.banco.NomeDe(r.Context(), jid.String()); n != "" {
				item["nome"] = n
			}
			if calou, _ := pediuSilencioEm(d.dir, jid); calou {
				item["nao_contatar"] = true // registrado antes de pedir silêncio: o envio recusa
			}
		}
		lista = append(lista, item)
	}
	return map[string]any{"destinos": lista, "teto": d.max}, nil
}

func (d *Destinos) remover(r *http.Request) (any, error) {
	p, err := lerPedidoDestino(r)
	if err != nil {
		return nil, err
	}
	apelido, err := apelidoValido(p.Apelido)
	if err != nil {
		return nil, err
	}
	d.sp.mu.Lock()
	ok, err := d.sp.banco.removerDestino(r.Context(), apelido)
	d.sp.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("%q não estava no registro", apelido)
	}
	return map[string]any{"apelido": apelido, "removido": true}, nil
}

// O teto do registro deste daemon, de --destinos-max: entre 1 e destinosTeto.
func tetoDeDestinos(n int) (int, error) {
	if n == 0 {
		return destinosPadrao, nil
	}
	if n < 1 || n > destinosTeto {
		return 0, fmt.Errorf("--destinos-max vai de 1 a %d (destinosTeto em destinos.go): acima disso o registro "+
			"vira lista de transmissão", destinosTeto)
	}
	return n, nil
}

// Um apelido é um nome curto, que começa por letra: assim nenhum apelido tem
// cara de número, e `enviar-destino 5551…` só pode ser a recusa que é.
func apelidoValido(s string) (string, error) {
	a := strings.ToLower(strings.TrimSpace(s))
	if a == "" {
		return "", fmt.Errorf("falta o apelido do destino (`destino listar` mostra os registrados)")
	}
	if soDigitos(a) != "" && strings.Trim(a, "+0123456789 ()-.") == "" {
		return "", fmt.Errorf("%q é um número, e o modo destino não manda para número: só para um apelido "+
			"registrado no terminal (`destino listar`)", s)
	}
	if len(a) > 32 {
		return "", fmt.Errorf("apelido com %d caracteres; o teto é 32", len(a))
	}
	for i, r := range a {
		letra := r >= 'a' && r <= 'z'
		if i == 0 && !letra {
			return "", fmt.Errorf("o apelido começa por letra (a–z): %q", s)
		}
		if !letra && !(r >= '0' && r <= '9') && r != '-' && r != '_' {
			return "", fmt.Errorf("o apelido usa só a–z, 0–9, - e _: %q", s)
		}
	}
	return a, nil
}

// O número como o registro guarda: só dígitos, com DDI, ou `eu`. Jid, grupo e
// canal não passam: o que tem @ não é telefone.
func numeroDeDestino(s string) (string, error) {
	t := strings.TrimSpace(s)
	if strings.EqualFold(t, destinoEu) {
		return destinoEu, nil
	}
	if strings.ContainsAny(t, "@:") {
		return "", fmt.Errorf("%q não é um número de telefone: o destino é sempre uma pessoa, dita pelo número com DDI (5551999998888) ou por `eu`", s)
	}
	if strings.Trim(t, "+0123456789 ()-.") != "" {
		return "", fmt.Errorf("%q não é um número de telefone (use só dígitos, com DDI: 5551999998888)", s)
	}
	n := soDigitos(t)
	if len(n) < 10 || len(n) > 15 {
		return "", fmt.Errorf("%q tem %d dígitos; um número com DDI tem de 10 a 15 (5551999998888)", s, len(n))
	}
	return n, nil
}

// -- o registro no banco ----------------------------------------------------

type destinoRegistrado struct {
	apelido, numero, origem string
	em                      time.Time
}

func (b *Banco) contarDestinos(ctx context.Context) (int, error) {
	var n int
	err := b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM destinos`).Scan(&n)
	return n, err
}

func (b *Banco) destino(ctx context.Context, apelido string) (destinoRegistrado, bool, error) {
	d := destinoRegistrado{apelido: apelido}
	var em int64
	err := b.db.QueryRowContext(ctx, `SELECT numero, criado_em FROM destinos WHERE apelido = ?`, apelido).
		Scan(&d.numero, &em)
	if errors.Is(err, sql.ErrNoRows) {
		return d, false, nil
	}
	if err != nil {
		return d, false, err
	}
	d.em = time.Unix(em, 0)
	return d, true, nil
}

func (b *Banco) listarDestinos(ctx context.Context) ([]destinoRegistrado, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT apelido, numero, COALESCE(origem, ''), criado_em FROM destinos ORDER BY apelido`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []destinoRegistrado
	for rows.Next() {
		var d destinoRegistrado
		var em int64
		if err := rows.Scan(&d.apelido, &d.numero, &d.origem, &em); err != nil {
			return nil, err
		}
		d.em = time.Unix(em, 0)
		out = append(out, d)
	}
	return out, rows.Err()
}

// Grava, se couber. O teto é conferido no MESMO comando que insere: dois
// pedidos juntos não passam do teto.
func (b *Banco) gravarDestino(ctx context.Context, apelido, numero, origem string, teto int, agora time.Time) error {
	if d, ok, err := b.destino(ctx, apelido); err != nil {
		return err
	} else if ok {
		return fmt.Errorf("o apelido %q já é de %s: remova antes (`destino remover %s`)", apelido, d.numero, apelido)
	}
	var outro string
	if err := b.db.QueryRowContext(ctx, `SELECT apelido FROM destinos WHERE numero = ?`, numero).Scan(&outro); err == nil {
		return fmt.Errorf("%s já está registrado como %q: um número, um apelido", numero, outro)
	}
	res, err := b.db.ExecContext(ctx, `
		INSERT INTO destinos (apelido, numero, origem, criado_em)
		SELECT ?, ?, ?, ? WHERE (SELECT COUNT(*) FROM destinos) < ?`,
		apelido, numero, origem, agora.Unix(), teto)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("o registro já tem %d destinos, que é o teto deste daemon (--destinos-max): remova um antes. "+
			"O teto existe para o registro não virar lista de transmissão", teto)
	}
	return nil
}

func (b *Banco) removerDestino(ctx context.Context, apelido string) (bool, error) {
	res, err := b.db.ExecContext(ctx, `DELETE FROM destinos WHERE apelido = ?`, apelido)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}
