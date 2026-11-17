package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

/* O MODO CANAL. O modo conversa (ponte.go) manda UMA mensagem a UMA pessoa,
   depois de alguém ver a prévia. Este modo posta SOZINHO, sem prévia — e por
   isso só tem um destino possível: um canal do WhatsApp que a PRÓPRIA conta
   administra. Pessoa, grupo e lista de transmissão continuam sem caminho
   nenhum até aqui: `canalDestino` recusa tudo que não for canal, e o canal tem
   que ser da conta (dono ou admin).

   Ele vem DESLIGADO. Só existe com `serve --canais`: quem usa a ponte para
   atender gente não ganha um botão de disparo por ter atualizado o binário.

   As travas contam do BANCO, como as do modo conversa: reiniciar o daemon não
   zera nada. Os tetos são de partida, ditos na recusa.

   A SÉRIE. Um post temático tem umas vinte mensagens seguidas (texto e imagem)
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
	canalImagemMax    = 5 << 20          // 5 MB
	canalTextoMax     = 4000
)

type Canais struct {
	cli   *whatsmeow.Client
	banco *Banco
	mu    sync.Mutex // uma postagem por vez: as travas leem e gravam no mesmo passo
}

func (c *Canais) rotas(mux *http.ServeMux, rota func(func(*http.Request) (any, error)) http.HandlerFunc) {
	mux.HandleFunc("/canal/listar", rota(c.listar))
	mux.HandleFunc("/canal/criar", rota(c.criar))
	mux.HandleFunc("/canal/postar", rota(c.postar))
}

func (c *Canais) conectado() error {
	if !c.cli.IsConnected() || !c.cli.IsLoggedIn() {
		return fmt.Errorf("a ponte não está conectada ao WhatsApp")
	}
	return nil
}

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

type pedidoPostar struct {
	Canal  string `json:"canal"`
	Texto  string `json:"texto"`
	Imagem string `json:"imagem,omitempty"` // caminho de arquivo NESTA máquina
	Chave  string `json:"chave,omitempty"`  // idempotência: a mesma chave não posta duas vezes
	Serie  string `json:"serie,omitempty"`  // as mensagens do mesmo post levam o mesmo id: entre elas o espaço é curto
}

func (c *Canais) postar(r *http.Request) (any, error) {
	var p pedidoPostar
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&p); err != nil {
		return nil, err
	}
	ctx := r.Context()
	jid, err := canalDestino(p.Canal)
	if err != nil {
		return nil, err
	}
	p.Texto = strings.TrimSpace(p.Texto)
	p.Chave = strings.TrimSpace(p.Chave)
	p.Serie = strings.TrimSpace(p.Serie)
	if p.Texto == "" && p.Imagem == "" {
		return nil, fmt.Errorf("nada para postar: falta texto ou imagem")
	}
	if len([]rune(p.Texto)) > canalTextoMax {
		return nil, fmt.Errorf("texto com %d caracteres; o teto é %d", len([]rune(p.Texto)), canalTextoMax)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	// A mesma chave já saiu: devolve o que saiu, sem postar de novo. É o que
	// deixa quem chama repetir depois de um timeout sem medo.
	if id, em, ok := c.banco.PostagemDaChave(ctx, jid.String(), p.Chave); ok {
		return map[string]any{"id": id, "em": em.Unix(), "canal": jid.String(), "repetida": true}, nil
	}
	recusar := func(motivo string, err error) (any, error) {
		c.banco.GravarPostagem(context.Background(), jid.String(), p, "recusado", motivo, "")
		return nil, err
	}
	if err := c.conectado(); err != nil {
		return nil, err
	}
	meta, err := c.cli.GetNewsletterInfo(ctx, jid)
	if err != nil {
		return nil, fmt.Errorf("ler o canal %s: %w", jid, err)
	}
	if v := vistoDe(meta); !v.Posta {
		return recusar("a conta não administra o canal",
			fmt.Errorf("a conta não administra o canal %q (papel: %s): o modo canal só posta em canal da própria conta",
				v.Nome, ou(v.Papel, "nenhum")))
	}
	if err := c.banco.CabeNoCanal(ctx, jid.String(), p.Texto, p.Serie, time.Now()); err != nil {
		return recusar(err.Error(), err)
	}

	msg, extra, err := c.montar(ctx, p)
	if err != nil {
		return recusar(err.Error(), err)
	}
	env, cancela := context.WithTimeout(ctx, 90*time.Second)
	defer cancela()
	resp, err := c.cli.SendMessage(env, jid, msg, extra...)
	if err != nil {
		return recusar(err.Error(), fmt.Errorf("postar no canal: %w", err))
	}
	c.banco.GravarPostagem(context.Background(), jid.String(), p, "postado", "", resp.ID)
	return map[string]any{"id": resp.ID, "em": resp.Timestamp.Unix(), "canal": jid.String(),
		"nome": meta.ThreadMeta.Name.Text}, nil
}

func (c *Canais) montar(ctx context.Context, p pedidoPostar) (*waE2E.Message, []whatsmeow.SendRequestExtra, error) {
	if p.Imagem == "" {
		return &waE2E.Message{Conversation: proto.String(p.Texto)}, nil, nil
	}
	dados, err := lerImagem(p.Imagem)
	if err != nil {
		return nil, nil, err
	}
	// Canal não é cifrado ponta a ponta: a mídia sobe sem chave, por um upload
	// próprio, e o envio leva o handle dela.
	up, err := c.cli.UploadNewsletter(ctx, dados, whatsmeow.MediaImage)
	if err != nil {
		return nil, nil, fmt.Errorf("subir a imagem: %w", err)
	}
	img := &waE2E.ImageMessage{
		Mimetype:   proto.String(http.DetectContentType(dados)),
		URL:        proto.String(up.URL),
		DirectPath: proto.String(up.DirectPath),
		FileSHA256: up.FileSHA256,
		FileLength: proto.Uint64(up.FileLength),
	}
	if p.Texto != "" {
		img.Caption = proto.String(p.Texto)
	}
	return &waE2E.Message{ImageMessage: img}, []whatsmeow.SendRequestExtra{{MediaHandle: up.Handle}}, nil
}

func lerImagem(caminho string) ([]byte, error) {
	info, err := os.Stat(caminho)
	if err != nil {
		return nil, fmt.Errorf("imagem: %w", err)
	}
	if info.Size() > canalImagemMax {
		return nil, fmt.Errorf("imagem com %d bytes; o teto é %d", info.Size(), canalImagemMax)
	}
	dados, err := os.ReadFile(caminho)
	if err != nil {
		return nil, err
	}
	if t := http.DetectContentType(dados); t != "image/jpeg" && t != "image/png" {
		return nil, fmt.Errorf("imagem precisa ser JPEG ou PNG (veio %s)", t)
	}
	return dados, nil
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
	var chave, serie sql.NullString
	if p.Chave != "" {
		chave = sql.NullString{String: p.Chave, Valid: true}
	}
	if p.Serie != "" {
		serie = sql.NullString{String: p.Serie, Valid: true}
	}
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO postagens (canal, chave, texto, imagem, estado, motivo, em, msg_id, serie)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		canal, chave, p.Texto, p.Imagem, estado, motivo, time.Now().Unix(), msgID, serie)
	return err
}

func (b *Banco) PostagemDaChave(ctx context.Context, canal, chave string) (string, time.Time, bool) {
	if chave == "" {
		return "", time.Time{}, false
	}
	var id string
	var em int64
	err := b.db.QueryRowContext(ctx, `
		SELECT COALESCE(msg_id,''), em FROM postagens
		 WHERE canal = ? AND chave = ? AND estado = 'postado' LIMIT 1`, canal, chave).Scan(&id, &em)
	if err != nil {
		return "", time.Time{}, false
	}
	return id, time.Unix(em, 0), true
}

// O espaço que a próxima mensagem precisa esperar depois da última que saiu:
// curto só quando a última é do MESMO canal e da MESMA série, e a série não é
// vazia. Banco antigo, sem a coluna preenchida, lê NULL e cai nos 60 s.
func (b *Banco) espacoDevido(ctx context.Context, canal, serie string) (ultima time.Time, espaco time.Duration, ok bool, err error) {
	var canalUltima string
	var serieUltima sql.NullString
	var em int64
	err = b.db.QueryRowContext(ctx, `
		SELECT canal, serie, em FROM postagens
		 WHERE estado = 'postado' ORDER BY em DESC, id DESC LIMIT 1`).
		Scan(&canalUltima, &serieUltima, &em)
	if err == sql.ErrNoRows {
		return time.Time{}, 0, false, nil
	}
	if err != nil {
		return time.Time{}, 0, false, err
	}
	espaco = canalEspaco
	if serie != "" && canalUltima == canal && serieUltima.Valid && serieUltima.String == serie {
		espaco = canalEspacoSerie
	}
	return time.Unix(em, 0), espaco, true, nil
}

// As travas do modo canal: o espaço desde a última mensagem e, numa consulta
// só, as contagens do que de fato saiu. Quem chama passa a série da mensagem
// ("" quando não tem): ela só afasta o espaço de 60 s, nunca os tetos.
func (b *Banco) CabeNoCanal(ctx context.Context, canal, texto, serie string, agora time.Time) error {
	var horaCanal, horaTotal, dia, repetida int
	err := b.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(CASE WHEN canal = ? AND em >= ? THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN em >= ? THEN 1 ELSE 0 END), 0),
		       COUNT(*),
		       COALESCE(SUM(CASE WHEN canal = ? AND texto = ? AND texto <> '' AND em >= ? THEN 1 ELSE 0 END), 0)
		  FROM postagens
		 WHERE estado = 'postado' AND em >= ?`,
		canal, agora.Add(-time.Hour).Unix(),
		agora.Add(-time.Hour).Unix(),
		canal, texto, agora.Add(-canalRepeteJanela).Unix(),
		agora.Add(-24*time.Hour).Unix()).
		Scan(&horaCanal, &horaTotal, &dia, &repetida)
	if err != nil {
		return err
	}
	ultima, espaco, houve, err := b.espacoDevido(ctx, canal, serie)
	if err != nil {
		return err
	}
	// O espaço conta desde a última mensagem que saiu, em qualquer canal. A
	// recusa diz quantos segundos faltam, arredondados para cima ("espere N s"):
	// é o que `canal serie` lê para esperar o bastante, sem adivinhar.
	if d := agora.Sub(ultima); houve && d < espaco {
		falta := int(math.Ceil((espaco - d).Seconds()))
		if espaco == canalEspacoSerie {
			return fmt.Errorf("espere %d s: dentro de uma série o modo canal deixa %s entre duas mensagens (canalEspacoSerie em canais.go)",
				falta, espaco)
		}
		return fmt.Errorf("espere %d s: o modo canal deixa %s entre dois posts diferentes, ou entre duas postagens sem série (canalEspaco em canais.go)",
			falta, espaco)
	}
	if repetida > 0 {
		return fmt.Errorf("este mesmo texto já foi postado neste canal nas últimas %s", canalRepeteJanela)
	}
	if horaCanal >= canalHoraCanal {
		return fmt.Errorf("já foram %d mensagens neste canal na última hora, que é o teto (canalHoraCanal em canais.go)", horaCanal)
	}
	if horaTotal >= canalHoraTotal {
		return fmt.Errorf("já foram %d mensagens na última hora, somando os canais, que é o teto (canalHoraTotal)", horaTotal)
	}
	if dia >= canalDiaTotal {
		return fmt.Errorf("já foram %d mensagens nas últimas 24 h, que é o teto (canalDiaTotal)", dia)
	}
	return nil
}
