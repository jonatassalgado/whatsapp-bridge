package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

/* `canal` fala com o daemon pelo elo, como o `mcp`: quem tem a conexão é o
   `serve --canais`, e só ele. Saída em JSON, para script e agente lerem. */

const ajudaCanal = `canal · o modo canal (precisa do serve com --canais)

  canal listar                                  os canais que a conta segue ou administra
  canal criar "<nome>" [--descricao "<texto>"] [--foto <arquivo>]
  canal postar <jid> [--texto "<texto>" | --texto-arquivo <arquivo>]
                     [--imagem <arquivo>] [--chave <id único>] [--serie <id>]
  canal serie <jid> <arquivo.json> [--serie <id>]

  Só posta em canal que a própria conta administra. Uma --chave repetida
  devolve a postagem que já saiu, sem postar de novo.

  Um post com várias mensagens é uma SÉRIE: as mensagens do mesmo post levam o
  mesmo --serie, e entre elas o espaço é de 3 s, em vez dos 60 s entre posts
  diferentes ou sem série. Os tetos (60 por canal e 120 no total por hora, 400
  em 24 h) contam cada mensagem, de série ou não.

  canal serie posta, uma por vez e na ordem, as mensagens de um arquivo:
    [{"texto": "*Quarta, 18 de novembro*"},
     {"texto": "Sexta tem cumbia", "imagem": "/caminho/cartaz.jpg"},
     {"imagem": "/caminho/mapa.png"}]
  Cada item tem texto, imagem ou os dois (a imagem leva o texto de legenda). A
  série leva o nome do arquivo sem a extensão, ou o --serie. O item n sai com a
  chave <série>-<nn>: rodar de novo pula o que já saiu e retoma no primeiro
  que não saiu, então não reordene itens de uma série começada. Uma linha de
  JSON por item. Se o daemon pedir espera, espera e tenta de novo (até 3
  vezes); qualquer outra recusa para a série e diz qual item e por quê.`

func Canal(dir string, args []string) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "ajuda" {
		fmt.Println(ajudaCanal)
		return nil
	}
	// A série tem o relógio dela: espera entre itens e leva bem mais que os 2
	// minutos de uma chamada só.
	if args[0] == "serie" {
		return canalSerie(dir, args[1:])
	}
	elo, err := AbrirEloCliente(dir)
	if err != nil {
		return err
	}
	ctx, cancela := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancela()

	var rota string
	var corpo any
	switch args[0] {
	case "listar":
		rota, corpo = "/canal/listar", map[string]any{}
	case "criar":
		if len(args) < 2 {
			return fmt.Errorf("canal criar \"<nome>\"")
		}
		op, err := opcoes(args[2:], "--descricao", "--foto")
		if err != nil {
			return err
		}
		rota = "/canal/criar"
		corpo = map[string]string{"Nome": args[1], "Descricao": op["--descricao"], "Foto": absoluto(op["--foto"])}
	case "postar":
		if len(args) < 2 {
			return fmt.Errorf("canal postar <jid> --texto \"…\"")
		}
		op, err := opcoes(args[2:], "--texto", "--texto-arquivo", "--imagem", "--chave", "--serie")
		if err != nil {
			return err
		}
		texto := op["--texto"]
		if f := op["--texto-arquivo"]; f != "" {
			b, err := os.ReadFile(f)
			if err != nil {
				return err
			}
			texto = string(b)
		}
		rota = "/canal/postar"
		corpo = pedidoPostar{Canal: args[1], Texto: texto, Imagem: absoluto(op["--imagem"]), Chave: op["--chave"], Serie: op["--serie"]}
	default:
		fmt.Println(ajudaCanal)
		return fmt.Errorf("subcomando desconhecido: %q", args[0])
	}
	out, err := elo.pedir(ctx, rota, corpo)
	if err != nil {
		return semModoCanal(err)
	}
	j, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(j))
	return nil
}

// Rota 404: o daemon está no ar, mas subiu sem --canais.
func semModoCanal(err error) error {
	if strings.Contains(err.Error(), "404") {
		return fmt.Errorf("o daemon está no ar sem o modo canal: suba com `serve --canais`")
	}
	return err
}

// O daemon pode rodar em outra pasta: o caminho do arquivo vai absoluto.
func absoluto(p string) string {
	if p == "" {
		return ""
	}
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return p
}

func opcoes(args []string, aceitas ...string) (map[string]string, error) {
	out := map[string]string{}
	for i := 0; i < len(args); i++ {
		nome, valor, temIgual := strings.Cut(args[i], "=")
		ok := false
		for _, a := range aceitas {
			ok = ok || a == nome
		}
		if !ok {
			return nil, fmt.Errorf("opção desconhecida: %q (aceitas: %s)", nome, strings.Join(aceitas, ", "))
		}
		if !temIgual {
			if i+1 >= len(args) {
				return nil, fmt.Errorf("%s precisa de um valor", nome)
			}
			valor = args[i+1]
			i++
		}
		out[nome] = valor
	}
	return out, nil
}
