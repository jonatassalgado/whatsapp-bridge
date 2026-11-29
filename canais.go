package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

/* O MODO CANAL. O modo conversa (ponte.go) manda UMA mensagem a UMA pessoa,
   depois de alguém ver a prévia. Este modo posta SOZINHO, sem prévia — e por
   isso só tem um destino possível: um canal do WhatsApp que a PRÓPRIA conta
   administra. Pessoa, grupo e lista de transmissão continuam sem caminho
   nenhum até aqui: `canalDestino` recusa tudo que não for canal, e o canal tem
   que ser da conta (dono ou admin).

   O caminho do envio é o do motor sem prévia (sem_previa.go), o mesmo do modo
   destino: aqui moram só os números do canal e a conferência do papel.

   Ele vem DESLIGADO. Só existe com `serve --canais`: quem usa a ponte para
   atender gente não ganha um botão de disparo por ter atualizado o binário.

   As travas contam do BANCO, como as do modo conversa: reiniciar o daemon não
   zera nada. Os tetos são de partida, ditos na recusa.

   A SÉRIE. Um post temático tem umas vinte mensagens seguidas (texto, imagem, vídeo)
   e, com 60 s entre duas postagens, levaria vinte minutos. Quem posta pode
   marcar as mensagens do mesmo post com um id de série, e só entre duas
   mensagens da MESMA série, no MESMO canal, o espaço cai para 3 s. Entre posts
   diferentes, ou sem série, continua 60 s. Os tetos por hora e por dia contam
   mensagens, séries ou não: a série encurta a espera, não o limite. */

const (
	canalEspaco       = 60 * time.Second // entre dois posts diferentes, ou duas postagens sem série
	canalEspacoSerie  = 3 * time.Second  // entre duas mensagens da mesma série, no mesmo canal
	canalHoraCanal    = 60               // mensagens por canal por hora
	canalHoraTotal    = 120              // mensagens por hora, todos os canais
	canalDiaTotal     = 400              // mensagens em 24 h, todos os canais
	canalRepeteJanela = 24 * time.Hour   // o mesmo texto no mesmo canal
)

type Canais struct {
	cli *whatsmeow.Client
	sp  *SemPrevia // o motor sem prévia, o mesmo do modo destino
}

func (c *Canais) rotas(mux *http.ServeMux, rota func(func(*http.Request) (any, error)) http.HandlerFunc) {
	mux.HandleFunc("/canal/listar", rota(c.listar))
	mux.HandleFunc("/canal/criar", rota(c.criar))
	mux.HandleFunc("/canal/postar", rota(c.sp.rota(c)))
}

func (c *Canais) conectado() error { return c.sp.conectado() }

// -- listar ----------------------------------------------------------------

type canalVisto struct {
	Jid   string `json:"jid"`
	Nome  string `json:"nome"`
	Papel string `json:"papel"`
	Link  string `json:"link,omitempty"`
	Posta bool   `json:"posta"`
}

func vistoDe(m *types.NewsletterMetadata) canalVisto {
	v := canalVisto{Jid: m.ID.String(), Nome: m.ThreadMeta.Name.Text}
	if m.ViewerMeta != nil {
		v.Papel = string(m.ViewerMeta.Role)
	}
	v.Posta = podePostar(v.Papel)
	if m.ThreadMeta.InviteCode != "" {
		v.Link = "https://whatsapp.com/channel/" + m.ThreadMeta.InviteCode
	}
	return v
}

func podePostar(papel string) bool {
	return papel == string(types.NewsletterRoleOwner) || papel == string(types.NewsletterRoleAdmin)
}

func (c *Canais) listar(r *http.Request) (any, error) {
	if err := c.conectado(); err != nil {
		return nil, err
	}
	lista, err := c.cli.GetSubscribedNewsletters(r.Context())
	if err != nil {
		return nil, fmt.Errorf("listar canais: %w", err)
	}
	out := []canalVisto{}
	for _, m := range lista {
		out = append(out, vistoDe(m))
	}
	return map[string]any{"canais": out}, nil
}

// -- criar -----------------------------------------------------------------

func (c *Canais) criar(r *http.Request) (any, error) {
	var p struct{ Nome, Descricao, Foto string }
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&p); err != nil {
		return nil, err
	}
	p.Nome = strings.TrimSpace(p.Nome)
	if p.Nome == "" {
		return nil, fmt.Errorf("o canal precisa de nome")
	}
	if err := c.conectado(); err != nil {
		return nil, err
	}
	par := whatsmeow.CreateNewsletterParams{Name: p.Nome, Description: strings.TrimSpace(p.Descricao)}
	if p.Foto != "" {
		foto, err := lerImagem(p.Foto)
		if err != nil {
			return nil, err
		}
		par.Picture = foto
	}
	// Uma conta que nunca criou canal precisa aceitar os termos de canal antes.
	// Aceitar de novo não faz mal; se falhar, a criação diz o porquê.
	_ = c.cli.AcceptTOSNotice(r.Context(), "20601218", "5")
	m, err := c.cli.CreateNewsletter(r.Context(), par)
	if err != nil {
		return nil, fmt.Errorf("criar o canal: %w", err)
	}
	return vistoDe(m), nil
}

// -- postar ----------------------------------------------------------------

/* Postar é o motor sem prévia (sem_previa.go) com as regras do canal: o alvo
   é um jid …@newsletter, e antes de mandar a ponte lê o canal e confere que a
   conta é dona ou admin. */

var regrasCanal = regrasSemPrevia{
	modo: "canal", plural: "canais", arquivo: "canais.go",
	espaco: canalEspaco, espacoSerie: canalEspacoSerie,
	horaAlvo: canalHoraCanal, horaTotal: canalHoraTotal, diaTotal: canalDiaTotal,
	repete: canalRepeteJanela,
}

func (c *Canais) regras() *regrasSemPrevia { return &regrasCanal }

func (c *Canais) alvo(_ context.Context, p *pedidoPostar) (alvoSemPrevia, error) {
	jid, err := canalDestino(p.Canal)
	if err != nil {
		return alvoSemPrevia{}, err
	}
	return alvoSemPrevia{jid: jid, canal: true, resposta: map[string]any{"canal": jid.String()}}, nil
}

func (c *Canais) autorizar(ctx context.Context, a *alvoSemPrevia) error {
	meta, err := c.cli.GetNewsletterInfo(ctx, a.jid)
	if err != nil {
		return fmt.Errorf("ler o canal %s: %w", a.jid, err)
	}
	v := vistoDe(meta)
	if !v.Posta {
		return fmt.Errorf("a conta não administra o canal %q (papel: %s): o modo canal só posta em canal da própria conta",
			v.Nome, ou(v.Papel, "nenhum"))
	}
	a.nome = v.Nome
	a.resposta["nome"] = v.Nome
	return nil
}

// Só canal. O resto é do modo conversa, e lá continua com prévia.
func canalDestino(s string) (types.JID, error) {
	jid, err := types.ParseJID(strings.TrimSpace(s))
	if err != nil {
		return jid, fmt.Errorf("jid inválido: %w (use o que `canal listar` mostra)", err)
	}
	if jid.Server != types.NewsletterServer {
		return jid, fmt.Errorf("o modo canal só posta em canal (…@newsletter); %q não é canal", s)
	}
	return jid, nil
}

// -- o banco ---------------------------------------------------------------

func (b *Banco) GravarPostagem(ctx context.Context, canal string, p pedidoPostar, estado, motivo, msgID string) error {
	return b.gravarSemPrevia(ctx, regrasCanal.modo, canal, "", p, estado, motivo, msgID, time.Now())
}

// As travas do modo canal (cabe, em sem_previa.go, com as regras do canal).
func (b *Banco) CabeNoCanal(ctx context.Context, canal, texto, serie string, agora time.Time) error {
	return b.cabe(ctx, &regrasCanal, canal, texto, serie, agora)
}
