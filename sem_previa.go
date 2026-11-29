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
	"path/filepath"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

/* O MOTOR SEM PRÉVIA. O modo conversa (ponte.go) só manda depois de alguém ver
   a prévia. Os modos que mandam SOZINHOS, para um agendador rodar sem ninguém
   olhando, passam todos por aqui: o modo canal (canais.go) e o de destinos
   confiáveis (destinos.go). O que muda de um modo para o outro é QUEM pode
   receber e os números dos tetos — `regrasSemPrevia` e `modoSemPrevia`. O
   resto é um caminho só:

     o pedido confere (texto ou um anexo, dentro do tamanho)
     → o modo diz quem recebe, sem rede (o tipo do jid, o registro)
     → a mesma --chave devolve o que já saiu, sem mandar de novo
     → o modo autoriza, com rede (o canal confere o papel da conta)
     → os tetos, contados do banco: reiniciar o daemon não zera nada
     → o anexo sobe, a mensagem sai, e tudo fica em `postagens`

   Uma mensagem por vez, somando os modos: as travas leem e gravam no mesmo
   passo, e dois pedidos juntos não podem ver o mesmo espaço livre.

   A SÉRIE. Um post temático tem várias mensagens seguidas, e com 60 s entre
   duas postagens levaria muitos minutos. As mensagens do mesmo post levam o
   mesmo id de série, e só entre duas mensagens da MESMA série, para o MESMO
   alvo, o espaço cai para 3 s. Os tetos por hora e por dia contam mensagens,
   séries ou não: a série encurta a espera, não o limite. */

// Os números de um modo. Cada modo conta só as próprias postagens: o canal não
// gasta o teto do destino, nem o destino o do canal.
type regrasSemPrevia struct {
	modo    string // o valor da coluna `modo` em postagens; NULL (linha antiga) lê como "canal"
	plural  string // "canais", "destinos": como a recusa chama a soma
	arquivo string // onde os números moram, para a recusa dizer onde mudar

	espaco      time.Duration // entre dois posts diferentes, ou duas postagens sem série
	espacoSerie time.Duration // entre duas mensagens da mesma série, para o mesmo alvo
	horaAlvo    int           // mensagens por alvo por hora
	diaAlvo     int           // mensagens por alvo em 24 h; 0 deixa só o teto total
	horaTotal   int           // mensagens por hora, somando os alvos do modo
	diaTotal    int           // mensagens em 24 h, somando os alvos do modo
	repete      time.Duration // o mesmo texto para o mesmo alvo, dentro desta janela, é recusado

	documento bool // aceita documento (o canal não: o WhatsApp não mostra documento em canal)
	conversa  bool // o alvo é uma conversa: digita antes, e a mensagem entra em `mensagens`
}

// O nome da constante, para a recusa dizer qual número barrou: canalHoraCanal,
// destinoDiaTotal… O prefixo é o modo; é a convenção de canais.go e destinos.go.
func (r *regrasSemPrevia) constante(sufixo string) string {
	return r.modo + sufixo
}

func (r *regrasSemPrevia) alvoMaiusculo() string {
	return strings.ToUpper(r.modo[:1]) + r.modo[1:]
}

// O que um modo diz do alvo antes de o motor mandar.
type alvoSemPrevia struct {
	jid      types.JID
	nome     string         // o nome do canal, ou o apelido do destino
	apelido  string         // só o modo destino: vai para a coluna `apelido`
	canal    bool           // canal não é cifrado: a mídia sobe sem chave, por upload próprio
	pasta    string         // de onde o anexo pode sair; "" em qualquer lugar (o modo canal)
	resposta map[string]any // o que o modo põe na resposta, além de id e em
}

// O jid na tabela; vazio quando a recusa veio antes de se saber quem é.
func (a *alvoSemPrevia) registro() string {
	if a.jid.IsEmpty() {
		return ""
	}
	return a.jid.String()
}

type modoSemPrevia interface {
	regras() *regrasSemPrevia
	// Quem recebe, sem rede. Uma recusa aqui é a do tipo ou do registro.
	alvo(ctx context.Context, p *pedidoPostar) (alvoSemPrevia, error)
	// Com rede, já depois da chave. O canal confere o papel da conta aqui.
	autorizar(ctx context.Context, a *alvoSemPrevia) error
}

// O que o motor usa do cliente do whatsmeow: o suficiente para o teste trocar.
type clienteSemPrevia interface {
	IsConnected() bool
	IsLoggedIn() bool
	SendMessage(ctx context.Context, to types.JID, msg *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error)
	Upload(ctx context.Context, dados []byte, tipo whatsmeow.MediaType) (whatsmeow.UploadResponse, error)
	UploadNewsletter(ctx context.Context, dados []byte, tipo whatsmeow.MediaType) (whatsmeow.UploadResponse, error)
}

type SemPrevia struct {
	cli   clienteSemPrevia
	banco *Banco
	// Antes de cada mensagem para uma conversa (regras.conversa). Nil não digita:
	// é o caso dos testes, que não querem esperar o segundo e meio.
	digitar func(ctx context.Context, jid types.JID, texto string)
	agora   func() time.Time
	mu      sync.Mutex // uma postagem por vez, somando os modos
}

func novoSemPrevia(cli clienteSemPrevia, b *Banco) *SemPrevia {
	return &SemPrevia{cli: cli, banco: b, agora: time.Now}
}

func (s *SemPrevia) conectado() error {
	if !s.cli.IsConnected() || !s.cli.IsLoggedIn() {
		return fmt.Errorf("a ponte não está conectada ao WhatsApp")
	}
	return nil
}

// A rota HTTP de um modo: lê o pedido e entrega ao motor.
func (s *SemPrevia) rota(m modoSemPrevia) func(*http.Request) (any, error) {
	return func(r *http.Request) (any, error) {
		var p pedidoPostar
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&p); err != nil {
			return nil, err
		}
		return s.postar(r.Context(), m, p)
	}
}

// -- o pedido --------------------------------------------------------------

// Uma mensagem que sai sem prévia. O canal é dito pelo jid; o destino, pelo
// apelido registrado — nunca por número.
type pedidoPostar struct {
	Canal     string `json:"canal,omitempty"`
	Destino   string `json:"destino,omitempty"` // o apelido, no modo destino
	Texto     string `json:"texto"`
	Imagem    string `json:"imagem,omitempty"`    // caminho de arquivo NESTA máquina
	Video     string `json:"video,omitempty"`     // idem: MP4, H.264 e AAC
	Documento string `json:"documento,omitempty"` // idem: só no modo destino
	Chave     string `json:"chave,omitempty"`     // idempotência: a mesma chave não posta duas vezes
	Serie     string `json:"serie,omitempty"`     // as mensagens do mesmo post levam o mesmo id: entre elas o espaço é curto
}

func (p *pedidoPostar) aparar() {
	p.Canal, p.Destino = strings.TrimSpace(p.Canal), strings.TrimSpace(p.Destino)
	p.Texto = strings.TrimSpace(p.Texto)
	p.Imagem, p.Video, p.Documento = strings.TrimSpace(p.Imagem), strings.TrimSpace(p.Video), strings.TrimSpace(p.Documento)
	p.Chave, p.Serie = strings.TrimSpace(p.Chave), strings.TrimSpace(p.Serie)
}

// O que o pedido diz, sem tocar no disco: texto ou um anexo (o texto vira
// legenda), e no máximo um anexo — dois anexos são duas mensagens.
func conferirPedido(p pedidoPostar, r *regrasSemPrevia) error {
	anexos := 0
	for _, c := range []string{p.Imagem, p.Video, p.Documento} {
		if c != "" {
			anexos++
		}
	}
	if p.Texto == "" && anexos == 0 {
		return fmt.Errorf("nada para mandar: falta texto ou anexo")
	}
	if anexos > 1 {
		return fmt.Errorf("um anexo por mensagem: imagem, vídeo ou documento (para mandar dois, use uma série)")
	}
	if p.Documento != "" && !r.documento {
		return fmt.Errorf("o modo %s não manda documento: o WhatsApp não mostra documento ali", r.modo)
	}
	if n := len([]rune(p.Texto)); n > textoSemPreviaMax {
		return fmt.Errorf("texto com %d caracteres; o teto é %d", n, textoSemPreviaMax)
	}
	return nil
}

// O daemon roda em outra pasta: caminho relativo apontaria para o lugar errado.
// Só o daemon confere (a linha de comando torna os caminhos absolutos antes).
func caminhosAbsolutos(p pedidoPostar) error {
	for _, c := range []string{p.Imagem, p.Video, p.Documento} {
		if c != "" && !filepath.IsAbs(c) {
			return fmt.Errorf("o caminho do anexo precisa ser absoluto: %q", c)
		}
	}
	return nil
}

const textoSemPreviaMax = 4000

// -- o caminho -------------------------------------------------------------

func (s *SemPrevia) postar(ctx context.Context, m modoSemPrevia, p pedidoPostar) (map[string]any, error) {
	r := m.regras()
	p.aparar()
	if err := conferirPedido(p, r); err != nil {
		return nil, err
	}
	if err := caminhosAbsolutos(p); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	a, err := m.alvo(ctx, &p)
	recusar := func(motivo string, err error) (map[string]any, error) {
		s.banco.gravarSemPrevia(context.Background(), r.modo, a.registro(), a.apelido, p, "recusado", motivo, "", s.agora())
		return nil, err
	}
	if err != nil {
		if a.registro() == "" && a.apelido == "" {
			return nil, err // nem se sabe a quem era: não há o que registrar
		}
		return recusar(err.Error(), err)
	}
	resposta := func(id string, em time.Time) map[string]any {
		out := map[string]any{"id": id, "em": em.Unix()}
		for k, v := range a.resposta {
			out[k] = v
		}
		return out
	}

	// A mesma chave já saiu: devolve o que saiu, sem mandar de novo. É o que
	// deixa quem chama repetir depois de um timeout sem medo.
	if id, em, ok := s.banco.PostagemDaChave(ctx, a.registro(), p.Chave); ok {
		out := resposta(id, em)
		out["repetida"] = true
		return out, nil
	}
	if err := s.conectado(); err != nil {
		return nil, err
	}
	if err := m.autorizar(ctx, &a); err != nil {
		return recusar(err.Error(), err)
	}
	if err := s.banco.cabe(ctx, r, a.registro(), p.Texto, p.Serie, s.agora()); err != nil {
		return recusar(err.Error(), err)
	}

	// O prazo vale para a subida do anexo e para o envio: um vídeo que não sobe
	// não segura a vez dos outros para sempre.
	env, cancela := context.WithTimeout(ctx, 90*time.Second)
	defer cancela()
	msg, extra, err := s.montar(env, r, &a, p)
	if err != nil {
		return recusar(err.Error(), err)
	}
	if r.conversa && s.digitar != nil {
		s.digitar(env, a.jid, p.Texto)
	}
	resp, err := s.cli.SendMessage(env, a.jid, msg, extra...)
	if err != nil {
		if r.conversa {
			err = traduzir463(err, a.apelido)
		}
		return recusar(err.Error(), fmt.Errorf("mandar para o %s: %w", r.modo, err))
	}
	// Saiu: a linha PRECISA existir, porque é ela que os tetos e a --chave contam.
	// Um banco ocupado ganha mais tentativas; se nem assim, o erro vai para o
	// console do daemon, que é onde alguém vai olhar.
	for tentativa := 0; ; tentativa++ {
		err := s.banco.gravarSemPrevia(context.Background(), r.modo, a.registro(), a.apelido, p, "postado", "", resp.ID, s.agora())
		if err == nil {
			break
		}
		if tentativa == 4 {
			fmt.Fprintf(os.Stderr, "!! %s %s: a mensagem %s SAIU, mas não ficou em postagens: %v\n", r.modo, a.registro(), resp.ID, err)
			break
		}
		time.Sleep(time.Duration(tentativa+1) * 200 * time.Millisecond)
	}
	if r.conversa {
		// Como no modo conversa: o que sai pela ponte entra em `mensagens` na
		// hora, e não quando (ou se) o eco voltar. O nome fica "" para não trocar
		// o nome da agenda pelo apelido.
		gravarUma(context.Background(), s.banco, resp.ID, a.registro(), "", "", true, resp.Timestamp, msg)
	}
	return resposta(resp.ID, resp.Timestamp), nil
}

// A mensagem do pedido: texto puro, ou o anexo com o texto de legenda. O canal
// não é cifrado ponta a ponta: a mídia sobe sem chave, por um upload próprio,
// e o envio leva o handle dela.
func (s *SemPrevia) montar(ctx context.Context, r *regrasSemPrevia, a *alvoSemPrevia, p pedidoPostar) (
	*waE2E.Message, []whatsmeow.SendRequestExtra, error) {

	an, err := anexoDoPedido(p, a.pasta)
	if err != nil || an == nil {
		if err == nil {
			return mensagemDeTexto(p.Texto), nil, nil
		}
		return nil, nil, err
	}
	subir := s.cli.Upload
	if a.canal {
		subir = s.cli.UploadNewsletter
	}
	up, err := subir(ctx, an.dados, an.tipoMidia())
	if err != nil {
		return nil, nil, fmt.Errorf("subir %s: %w", an.oQue(), err)
	}
	var extra []whatsmeow.SendRequestExtra
	if a.canal {
		extra = []whatsmeow.SendRequestExtra{{MediaHandle: up.Handle}}
	}
	return an.mensagem(p.Texto, up), extra, nil
}

// -- o banco ---------------------------------------------------------------

func nulo(s string) sql.NullString {
	return sql.NullString{String: s, Valid: s != ""}
}

func (b *Banco) gravarSemPrevia(ctx context.Context, modo, alvo, apelido string, p pedidoPostar, estado, motivo, msgID string, em time.Time) error {
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO postagens (canal, chave, texto, imagem, estado, motivo, em, msg_id, serie, modo, apelido, video, documento)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		alvo, nulo(p.Chave), p.Texto, p.Imagem, estado, motivo, em.Unix(), msgID, nulo(p.Serie),
		modo, nulo(apelido), nulo(p.Video), nulo(p.Documento))
	return err
}

// A coluna se chama `canal` desde a 0.3.0, quando só havia canal; hoje guarda
// o jid de quem recebeu, em qualquer modo. Os jids não se cruzam (canal é
// …@newsletter, destino é pessoa), então a chave por jid não confunde os modos.
func (b *Banco) PostagemDaChave(ctx context.Context, alvo, chave string) (string, time.Time, bool) {
	if chave == "" || alvo == "" {
		return "", time.Time{}, false
	}
	var id string
	var em int64
	err := b.db.QueryRowContext(ctx, `
		SELECT COALESCE(msg_id,''), em FROM postagens
		 WHERE canal = ? AND chave = ? AND estado = 'postado' LIMIT 1`, alvo, chave).Scan(&id, &em)
	if err != nil {
		return "", time.Time{}, false
	}
	return id, time.Unix(em, 0), true
}

const doModo = `COALESCE(modo, 'canal') = ?`

// O espaço que a próxima mensagem precisa esperar depois da última que saiu
// NESTE modo: curto só quando a última é do MESMO alvo e da MESMA série, e a
// série não é vazia. Linha antiga, sem a série, lê NULL e cai no espaço longo.
func (b *Banco) espacoDevido(ctx context.Context, r *regrasSemPrevia, alvo, serie string) (ultima time.Time, espaco time.Duration, ok bool, err error) {
	var alvoUltima string
	var serieUltima sql.NullString
	var em int64
	err = b.db.QueryRowContext(ctx, `
		SELECT canal, serie, em FROM postagens
		 WHERE estado = 'postado' AND `+doModo+` ORDER BY em DESC, id DESC LIMIT 1`, r.modo).
		Scan(&alvoUltima, &serieUltima, &em)
	if err == sql.ErrNoRows {
		return time.Time{}, 0, false, nil
	}
	if err != nil {
		return time.Time{}, 0, false, err
	}
	espaco = r.espaco
	if serie != "" && alvoUltima == alvo && serieUltima.Valid && serieUltima.String == serie {
		espaco = r.espacoSerie
	}
	return time.Unix(em, 0), espaco, true, nil
}

// As travas de um modo: o espaço desde a última mensagem e, numa consulta só,
// as contagens do que de fato saiu. Quem chama passa a série da mensagem (""
// quando não tem): ela só afasta o espaço longo, nunca os tetos.
func (b *Banco) cabe(ctx context.Context, r *regrasSemPrevia, alvo, texto, serie string, agora time.Time) error {
	var horaAlvo, diaAlvo, horaTotal, dia, repetida int
	hora := agora.Add(-time.Hour).Unix()
	err := b.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(CASE WHEN canal = ? AND em >= ? THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN canal = ? THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN em >= ? THEN 1 ELSE 0 END), 0),
		       COUNT(*),
		       COALESCE(SUM(CASE WHEN canal = ? AND texto = ? AND texto <> '' AND em >= ? THEN 1 ELSE 0 END), 0)
		  FROM postagens
		 WHERE estado = 'postado' AND em >= ? AND `+doModo,
		alvo, hora,
		alvo,
		hora,
		alvo, texto, agora.Add(-r.repete).Unix(),
		agora.Add(-24*time.Hour).Unix(), r.modo).
		Scan(&horaAlvo, &diaAlvo, &horaTotal, &dia, &repetida)
	if err != nil {
		return err
	}
	ultima, espaco, houve, err := b.espacoDevido(ctx, r, alvo, serie)
	if err != nil {
		return err
	}
	// O espaço conta desde a última mensagem que saiu neste modo, para qualquer
	// alvo. A recusa diz quantos segundos faltam, arredondados para cima
	// ("espere N s"): é o que a série lê para esperar o bastante, sem adivinhar.
	if d := agora.Sub(ultima); houve && d < espaco {
		falta := int(math.Ceil((espaco - d).Seconds()))
		if espaco == r.espacoSerie {
			return fmt.Errorf("espere %d s: dentro de uma série o modo %s deixa %s entre duas mensagens (%s em %s)",
				falta, r.modo, espaco, r.constante("EspacoSerie"), r.arquivo)
		}
		return fmt.Errorf("espere %d s: o modo %s deixa %s entre dois posts diferentes, ou entre duas postagens sem série (%s em %s)",
			falta, r.modo, espaco, r.constante("Espaco"), r.arquivo)
	}
	if repetida > 0 {
		return fmt.Errorf("este mesmo texto já foi postado neste %s nas últimas %s", r.modo, r.repete)
	}
	if horaAlvo >= r.horaAlvo {
		return fmt.Errorf("já foram %d mensagens neste %s na última hora, que é o teto (%s em %s)",
			horaAlvo, r.modo, r.constante("Hora"+r.alvoMaiusculo()), r.arquivo)
	}
	if r.diaAlvo > 0 && diaAlvo >= r.diaAlvo {
		return fmt.Errorf("já foram %d mensagens neste %s nas últimas 24 h, que é o teto (%s em %s)",
			diaAlvo, r.modo, r.constante("Dia"+r.alvoMaiusculo()), r.arquivo)
	}
	if horaTotal >= r.horaTotal {
		return fmt.Errorf("já foram %d mensagens na última hora, somando os %s, que é o teto (%s)",
			horaTotal, r.plural, r.constante("HoraTotal"))
	}
	if dia >= r.diaTotal {
		return fmt.Errorf("já foram %d mensagens nas últimas 24 h, somando os %s, que é o teto (%s)",
			dia, r.plural, r.constante("DiaTotal"))
	}
	return nil
}
