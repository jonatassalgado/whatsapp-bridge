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

/* `canal serie`: um post temático são umas vinte mensagens seguidas, de texto e
   de imagem, e com 60 s entre elas levaria vinte minutos. A série deixa o
   arquivo dizer o post inteiro e posta os itens na ordem, com o espaço curto
   (3 s) que o daemon dá a mensagens da mesma série.

   A promessa da ponte segue de pé: UMA mensagem por vez, só em canal da própria
   conta, pela MESMA rota de `canal postar` e com as MESMAS travas. Aqui não há
   rota nova nem trava nova: só se repete a chamada, em ordem, esperando o
   espaço. Quem barra continua sendo o daemon, e ele barra no meio da série como
   barraria numa postagem avulsa.

   Cada item leva a chave `<série>-<nn>`. Rodar de novo o mesmo arquivo pula o
   que já saiu (o daemon devolve a postagem da chave, sem postar) e retoma no
   primeiro item que não saiu. Por isso não se reordena nem se apaga item de uma
   série já começada: a chave é a posição. */

const (
	serieTentativas = 3                      // quantas vezes espera e tenta de novo, por item
	serieMargem     = 250 * time.Millisecond // folga sobre o espaço, para não bater na recusa por um fio
)

// O que o arquivo guarda de cada mensagem. Texto sem imagem vira texto; imagem
// sem texto vira imagem; imagem com texto vira imagem com legenda.
type itemSerie struct {
	Texto  string `json:"texto"`
	Imagem string `json:"imagem"` // caminho de arquivo NESTA máquina
}

// Só o que o arquivo diz, sem tocar no disco: é o que os testes exercitam.
// Campo desconhecido é erro, porque "imagen" digitado errado postaria o texto
// sem a imagem, em silêncio, no meio de um post de vinte mensagens.
func parseSerie(dados []byte) ([]itemSerie, error) {
	dec := json.NewDecoder(bytes.NewReader(dados))
	dec.DisallowUnknownFields()
	var itens []itemSerie
	if err := dec.Decode(&itens); err != nil {
		return nil, fmt.Errorf("a série é uma lista JSON de {\"texto\": \"…\", \"imagem\": \"/caminho.jpg\"}: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("a série tem conteúdo depois da lista")
	}
	if len(itens) == 0 {
		return nil, fmt.Errorf("a série está vazia")
	}
	for i := range itens {
		itens[i].Texto = strings.TrimSpace(itens[i].Texto)
		itens[i].Imagem = strings.TrimSpace(itens[i].Imagem)
		if itens[i].Texto == "" && itens[i].Imagem == "" {
			return nil, fmt.Errorf("item %d: falta texto ou imagem", i+1)
		}
		if n := len([]rune(itens[i].Texto)); n > canalTextoMax {
			return nil, fmt.Errorf("item %d: texto com %d caracteres; o teto é %d", i+1, n, canalTextoMax)
		}
	}
	return itens, nil
}

// Lê o arquivo e confere as imagens ANTES de postar o primeiro item: um caminho
// errado no item 12 não pode aparecer com onze mensagens já publicadas.
func lerSerie(caminho string) ([]itemSerie, error) {
	dados, err := os.ReadFile(caminho)
	if err != nil {
		return nil, err
	}
	itens, err := parseSerie(dados)
	if err != nil {
		return nil, err
	}
	for i := range itens {
		if itens[i].Imagem == "" {
			continue
		}
		itens[i].Imagem = absoluto(itens[i].Imagem) // o daemon pode rodar em outra pasta
		if _, err := lerImagem(itens[i].Imagem); err != nil {
			return nil, fmt.Errorf("item %d: %w", i+1, err)
		}
	}
	return itens, nil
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

// A recusa de espaço do daemon começa por "espere N s" (CabeNoCanal em
// canais.go). É o único erro que vale esperar e tentar de novo: os tetos e o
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

// Posta os itens um por vez, na ordem. `dorme` é o relógio (time.Sleep fora dos
// testes). Para na primeira recusa que não é de espaço, dizendo qual item e por quê.
func postarSerie(ctx context.Context, elo posteiro, canal, serie string, itens []itemSerie,
	saida, aviso io.Writer, dorme func(time.Duration)) error {

	enc := json.NewEncoder(saida)
	enc.SetEscapeHTML(false)
	saiu := false // o item anterior saiu agora: o próximo espera o espaço da série
	for i, it := range itens {
		if saiu {
			dorme(canalEspacoSerie + serieMargem)
			saiu = false
		}
		linha := linhaSerie{Item: i + 1, De: len(itens), Chave: chaveDoItem(serie, i+1)}
		corpo := pedidoPostar{Canal: canal, Texto: it.Texto, Imagem: it.Imagem, Chave: linha.Chave, Serie: serie}

		var res map[string]any
		var err error
		for tentativa := 0; ; tentativa++ {
			pedido, cancela := context.WithTimeout(ctx, 2*time.Minute)
			res, err = elo.pedir(pedido, "/canal/postar", corpo)
			cancela()
			if err == nil {
				break
			}
			err = semModoCanal(err)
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

// `canal serie <jid> <arquivo.json> [--serie <id>]`. O arquivo e o canal são
// conferidos antes de abrir o elo: erro de digitação não precisa de daemon.
func canalSerie(dir string, args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("canal serie <jid> <arquivo.json> [--serie <id>]")
	}
	if _, err := canalDestino(args[0]); err != nil {
		return err
	}
	op, err := opcoes(args[2:], "--serie")
	if err != nil {
		return err
	}
	itens, err := lerSerie(args[1])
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
	return postarSerie(context.Background(), elo, args[0], serie, itens, os.Stdout, os.Stderr, time.Sleep)
}
