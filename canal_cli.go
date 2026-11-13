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
                     [--imagem <arquivo>] [--chave <id único>]

  Só posta em canal que a própria conta administra. Uma --chave repetida
  devolve a postagem que já saiu, sem postar de novo.`

func Canal(dir string, args []string) error {
	if len(args) == 0 {
		fmt.Println(ajudaCanal)
		return nil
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
		op, err := opcoes(args[2:], "--texto", "--texto-arquivo", "--imagem", "--chave")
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
		corpo = pedidoPostar{Canal: args[1], Texto: texto, Imagem: absoluto(op["--imagem"]), Chave: op["--chave"]}
	default:
		fmt.Println(ajudaCanal)
		return fmt.Errorf("subcomando desconhecido: %q", args[0])
	}
	out, err := elo.pedir(ctx, rota, corpo)
	if err != nil {
		if strings.Contains(err.Error(), "404") {
			return fmt.Errorf("o daemon está no ar sem o modo canal: suba com `serve --canais`")
		}
		return err
	}
	j, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(j))
	return nil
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
