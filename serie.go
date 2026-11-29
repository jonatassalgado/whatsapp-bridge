package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

/* A SÉRIE, nos dois modos sem prévia: `canal serie` e `destino serie`. Um post
   temático são várias mensagens seguidas, de texto, imagem e vídeo, e com 60 s
   entre elas levaria minutos. A série deixa o arquivo dizer o post inteiro e
   manda os itens na ordem, com o espaço curto (3 s) que o daemon dá a mensagens
   da mesma série.

   A promessa da ponte segue de pé: UMA mensagem por vez, só para um alvo que o
   modo aceita, pela MESMA rota de `canal postar` (ou `destino enviar`) e com as
   MESMAS travas. Aqui não há rota nova nem trava nova: só se repete a chamada,
   em ordem, esperando o espaço. Quem barra continua sendo o daemon, e ele barra
   no meio da série como barraria numa mensagem avulsa.

   Cada item leva a chave `<série>-<nn>`. Rodar de novo o mesmo arquivo pula o
   que já saiu (o daemon devolve a postagem da chave, sem postar) e retoma no
   primeiro item que não saiu. Por isso não se reordena nem se apaga item de uma
   série já começada: a chave é a posição. */

const (
	serieTentativas = 3                      // quantas vezes espera e tenta de novo, por item
	serieMargem     = 250 * time.Millisecond // folga sobre o espaço, para não bater na recusa por um fio
)

// Como a linha de comando fala com um modo sem prévia: a rota, o campo que diz
// o alvo, e a flag do `serve` que liga o modo.
type modoCLI struct {
	nome   string
	rota   string
	flag   string
	regras *regrasSemPrevia
}

var (
	cliCanal   = modoCLI{nome: "canal", rota: "/canal/postar", flag: "--canais", regras: &regrasCanal}
	cliDestino = modoCLI{nome: "destino", rota: "/destino/enviar", flag: "--destinos", regras: &regrasDestino}
)

// O pedido para este alvo: o canal pelo jid, o destino pelo apelido.
func (m modoCLI) pedido(alvo string) pedidoPostar {
	if m.nome == "canal" {
		return pedidoPostar{Canal: alvo}
	}
	return pedidoPostar{Destino: alvo}
}

// Rota 404: o daemon está no ar, mas subiu sem a flag do modo.
func (m modoCLI) semModo(err error) error {
	if err != nil && strings.Contains(err.Error(), "404") {
		return fmt.Errorf("o daemon está no ar sem o modo %s: suba com `serve %s`", m.nome, m.flag)
	}
	return err
}

// As opções de uma mensagem, iguais nos dois modos. --legenda é o mesmo que
// --texto: com um anexo, o texto vai de legenda.
var opcoesDeMensagem = []string{"--texto", "--texto-arquivo", "--legenda", "--imagem", "--video", "--documento", "--chave", "--serie"}

func pedidoDasOpcoes(m modoCLI, alvo string, args []string) (pedidoPostar, error) {
	p := m.pedido(alvo)
	op, err := opcoes(args, opcoesDeMensagem...)
	if err != nil {
		return p, err
	}
	textos := 0
	for _, k := range []string{"--texto", "--texto-arquivo", "--legenda"} {
		if _, ok := op[k]; ok {
			textos++
		}
	}
	if textos > 1 {
		return p, fmt.Errorf("use só um de --texto, --texto-arquivo e --legenda")
	}
	p.Texto = op["--texto"] + op["--legenda"]
	if f := op["--texto-arquivo"]; f != "" {
		b, err := os.ReadFile(f)
		if err != nil {
			return p, err
		}
		p.Texto = string(b)
	}
	p.Imagem, p.Video, p.Documento = absoluto(op["--imagem"]), absoluto(op["--video"]), absoluto(op["--documento"])
	p.Chave, p.Serie = op["--chave"], op["--serie"]
	p.aparar()
	// Erro de digitação não precisa de daemon: o pedido é conferido aqui também.
	return p, conferirPedido(p, m.regras)
}

// O que o arquivo guarda de cada mensagem. Texto sem anexo vira texto; anexo
// sem texto vira anexo; anexo com texto leva o texto de legenda. Um anexo por
// item: imagem, vídeo ou documento (documento só no modo destino).
type itemSerie struct {
	Texto     string `json:"texto"`
	Imagem    string `json:"imagem"`    // caminho de arquivo NESTA máquina
	Video     string `json:"video"`     // idem: MP4, H.264 e AAC
	Documento string `json:"documento"` // idem
}

func (it itemSerie) pedido(base pedidoPostar) pedidoPostar {
	base.Texto, base.Imagem, base.Video, base.Documento = it.Texto, it.Imagem, it.Video, it.Documento
	return base
}

// Só o que o arquivo diz, sem tocar no disco: é o que os testes exercitam.
// Campo desconhecido é erro, porque "imagen" digitado errado postaria o texto
// sem a imagem, em silêncio, no meio de um post de vinte mensagens.
func parseSerie(dados []byte, r *regrasSemPrevia) ([]itemSerie, error) {
	dec := json.NewDecoder(bytes.NewReader(dados))
	dec.DisallowUnknownFields()
	var itens []itemSerie
	if err := dec.Decode(&itens); err != nil {
		return nil, fmt.Errorf("a série é uma lista JSON de {\"texto\": \"…\", \"imagem\" | \"video\" | \"documento\": \"/caminho\"}: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("a série tem conteúdo depois da lista")
	}
	if len(itens) == 0 {
		return nil, fmt.Errorf("a série está vazia")
	}
	for i := range itens {
		p := itens[i].pedido(pedidoPostar{})
		p.aparar()
		itens[i] = itemSerie{Texto: p.Texto, Imagem: p.Imagem, Video: p.Video, Documento: p.Documento}
		if err := conferirPedido(p, r); err != nil {
			return nil, fmt.Errorf("item %d: %w", i+1, err)
		}
	}
	return itens, nil
}

// Lê o arquivo e confere os anexos ANTES de mandar o primeiro item: um caminho
// errado, ou um vídeo que não toca, no item 12 não pode aparecer com onze
// mensagens já publicadas.
func lerSerie(caminho string, r *regrasSemPrevia) ([]itemSerie, error) {
	dados, err := os.ReadFile(caminho)
	if err != nil {
		return nil, err
	}
	itens, err := parseSerie(dados, r)
	if err != nil {
		return nil, err
	}
	for i := range itens {
		// O daemon pode rodar em outra pasta: os caminhos vão absolutos.
		itens[i].Imagem, itens[i].Video, itens[i].Documento =
			absoluto(itens[i].Imagem), absoluto(itens[i].Video), absoluto(itens[i].Documento)
		if _, err := anexoDoPedido(itens[i].pedido(pedidoPostar{}), ""); err != nil {
			return nil, fmt.Errorf("item %d: %w", i+1, err)
		}
	}
	return itens, nil
}

func anexosNaPasta(itens []itemSerie, pasta string) error {
	for i, it := range itens {
		for _, c := range []string{it.Imagem, it.Video, it.Documento} {
			if c == "" {
				continue
			}
			if _, err := dentroDaPasta(pasta, c); err != nil {
				return fmt.Errorf("item %d: %w", i+1, err)
			}
		}
	}
	return nil
}

// O nome do arquivo, sem a extensão: `quarta-18.json` é a série `quarta-18`.
func serieDoArquivo(caminho string) string {
	base := filepath.Base(caminho)
	return strings.TrimSuffix(base, filepath.Ext(base))
}

// A chave do item n (a partir de 1): a mesma série, o mesmo arquivo e a mesma
// posição dão sempre a mesma chave, e é isso que torna a repetição segura.
func chaveDoItem(serie string, n int) string {
	return fmt.Sprintf("%s-%02d", serie, n)
}

// A recusa de espaço do daemon começa por "espere N s" (cabe, em
// sem_previa.go). É o único erro que vale esperar e tentar de novo: os tetos e o
// texto repetido não passam com o tempo de uma série.
func esperaDoErro(err error) (time.Duration, bool) {
	var n int
	if _, e := fmt.Sscanf(err.Error(), "espere %d s", &n); e != nil || n < 1 {
		return 0, false
	}
	return time.Duration(n) * time.Second, true
}

// O que `postarSerie` pede ao daemon: a mesma coisa que o EloCliente faz, e
// nada mais. Existe para o teste poder responder no lugar do daemon.
type posteiro interface {
	pedir(ctx context.Context, rota string, corpo any) (map[string]any, error)
}

// Uma linha de saída por item, em JSON, para quem chama ler.
type linhaSerie struct {
	Item   int    `json:"item"`
	De     int    `json:"de"`
	Chave  string `json:"chave"`
	Estado string `json:"estado"` // postado | pulado (a chave já tinha saído) | parou
	ID     string `json:"id,omitempty"`
	Erro   string `json:"erro,omitempty"`
}

// Manda os itens um por vez, na ordem. `dorme` é o relógio (time.Sleep fora dos
// testes). Para na primeira recusa que não é de espaço, dizendo qual item e por quê.
func postarSerie(ctx context.Context, elo posteiro, m modoCLI, alvo, serie string, itens []itemSerie,
	saida, aviso io.Writer, dorme func(time.Duration)) error {

	enc := json.NewEncoder(saida)
	enc.SetEscapeHTML(false)
	saiu := false // o item anterior saiu agora: o próximo espera o espaço da série
	for i, it := range itens {
		if saiu {
			dorme(m.regras.espacoSerie + serieMargem)
			saiu = false
		}
		linha := linhaSerie{Item: i + 1, De: len(itens), Chave: chaveDoItem(serie, i+1)}
		corpo := it.pedido(m.pedido(alvo))
		corpo.Chave, corpo.Serie = linha.Chave, serie

		var res map[string]any
		var err error
		for tentativa := 0; ; tentativa++ {
			pedido, cancela := context.WithTimeout(ctx, 2*time.Minute)
			res, err = elo.pedir(pedido, m.rota, corpo)
			cancela()
			if err == nil {
				break
			}
			err = m.semModo(err)
			espera, ehEspera := esperaDoErro(err)
			if !ehEspera || tentativa >= serieTentativas {
				break
			}
			fmt.Fprintf(aviso, "item %d de %d: o daemon pede %s de espaço; esperando (tentativa %d de %d)\n",
				i+1, len(itens), espera, tentativa+1, serieTentativas)
			dorme(espera + serieMargem)
		}
		if err != nil {
			linha.Estado, linha.Erro = "parou", err.Error()
			enc.Encode(linha)
			return fmt.Errorf("a série parou no item %d de %d (chave %s): %w\nrode o mesmo comando de novo para retomar: o que já saiu é pulado",
				i+1, len(itens), linha.Chave, err)
		}
		linha.ID, _ = res["id"].(string)
		if repetida, _ := res["repetida"].(bool); repetida {
			linha.Estado = "pulado"
		} else {
			linha.Estado = "postado"
			saiu = true
		}
		enc.Encode(linha)
	}
	return nil
}

// `canal serie <jid> <arquivo.json> [--serie <id>]`, e `destino serie
// <apelido> <arquivo.json>`. O arquivo e o alvo são conferidos antes de abrir o
// elo: erro de digitação não precisa de daemon.
func serieDaLinha(dir string, m modoCLI, args []string) error {
	alvo, conferir := "apelido", func(s string) error { _, err := apelidoValido(s); return err }
	if m.nome == "canal" {
		alvo, conferir = "jid", func(s string) error { _, err := canalDestino(s); return err }
	}
	if len(args) < 2 {
		return fmt.Errorf("%s serie <%s> <arquivo.json> [--serie <id>]", m.nome, alvo)
	}
	err := conferir(args[0])
	if err != nil {
		return err
	}
	op, err := opcoes(args[2:], "--serie")
	if err != nil {
		return err
	}
	itens, err := lerSerie(args[1], m.regras)
	if err != nil {
		return err
	}
	serie := strings.TrimSpace(op["--serie"])
	if serie == "" {
		serie = serieDoArquivo(args[1])
	}
	if serie == "" {
		return fmt.Errorf("o arquivo %q não dá nome a uma série: use --serie <id>", args[1])
	}
	elo, err := AbrirEloCliente(dir)
	if err != nil {
		return err
	}
	// No modo destino, anexo só sai da pasta de saída do daemon: confere todos
	// antes do primeiro item, como os outros erros do arquivo.
	if m.nome == "destino" {
		ctx, cancela := context.WithTimeout(context.Background(), 30*time.Second)
		res, err := elo.pedir(ctx, "/destino/listar", map[string]any{})
		cancela()
		if err != nil {
			return m.semModo(err)
		}
		if err := anexosNaPasta(itens, campo(res, "anexos")); err != nil {
			return err
		}
	}
	return postarSerie(context.Background(), elo, m, args[0], serie, itens, os.Stdout, os.Stderr, time.Sleep)
}
