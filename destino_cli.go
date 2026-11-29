package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

/* `destino` fala com o daemon pelo elo, como `canal`: quem tem a conexão e o
   registro é o `serve --destinos`, e só ele. Sem a flag, tudo aqui responde que
   o modo está desligado — o registro inclusive. Saída em JSON, para script e
   agente lerem. */

const ajudaDestino = `destino · destinos confiáveis (precisa do serve com --destinos)

  destino adicionar <apelido> <número | eu>     registra um destino (número com DDI)
  destino listar                                os destinos registrados, e o teto
  destino remover <apelido>
  destino enviar <apelido> [--texto "<texto>" | --texto-arquivo <arquivo> | --legenda "<texto>"]
                           [--imagem <arquivo> | --video <arquivo.mp4> | --documento <arquivo>]
                           [--chave <id único>] [--serie <id>]
  destino serie <apelido> <arquivo.json> [--serie <id>]

  enviar-destino <apelido> … é o mesmo que destino enviar.

  Manda SEM PRÉVIA, e só para um apelido do registro: número solto é recusado.
  "eu" é a conversa da própria conta consigo mesma («Mensagem para mim»). O
  registro tem teto (5, ou o --destinos-max do serve, até 20), que vale também
  para as pessoas diferentes alcançadas em 24 h, e quem está no nao-contatar não
  entra nem recebe. Uma --chave repetida devolve o envio que já saiu, sem
  mandar de novo.

  Anexo só sai da pasta de saída do serve: saida/ no diretório da ponte, ou a
  do --destinos-anexos.

  Tetos (contados do banco): 60 s entre dois posts, 3 s entre duas mensagens da
  mesma série, 20 mensagens por destino por hora e 60 em 24 h, 40 por hora e
  150 em 24 h somando os destinos.

  destino serie manda, uma por vez e na ordem, as mensagens de um arquivo, no
  formato de canal serie:
    [{"imagem": "/caminho/story.jpg"},
     {"texto": "https://exemplo.com/a-peca"}]
  Cada item tem texto, um anexo (imagem, vídeo ou documento) ou os dois. Vídeo
  é MP4 com H.264 e AAC, até 16 MB.`

func Destino(dir string, args []string) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "ajuda" {
		fmt.Println(ajudaDestino)
		return nil
	}
	if args[0] == "serie" {
		return serieDaLinha(dir, cliDestino, args[1:])
	}

	var rota string
	var corpo any
	switch args[0] {
	case "adicionar":
		if len(args) != 3 {
			return fmt.Errorf("destino adicionar <apelido> <número | eu>")
		}
		if _, err := apelidoValido(args[1]); err != nil {
			return err
		}
		if _, err := numeroDeDestino(args[2]); err != nil {
			return err
		}
		rota, corpo = "/destino/adicionar", pedidoDestino{Apelido: args[1], Numero: args[2], Origem: "cli"}
	case "listar":
		rota, corpo = "/destino/listar", map[string]any{}
	case "remover":
		if len(args) != 2 {
			return fmt.Errorf("destino remover <apelido>")
		}
		rota, corpo = "/destino/remover", pedidoDestino{Apelido: args[1]}
	case "enviar":
		if len(args) < 2 {
			return fmt.Errorf("destino enviar <apelido> --texto \"…\"")
		}
		if _, err := apelidoValido(args[1]); err != nil {
			return err
		}
		p, err := pedidoDasOpcoes(cliDestino, args[1], args[2:])
		if err != nil {
			return err
		}
		rota, corpo = cliDestino.rota, p
	default:
		fmt.Println(ajudaDestino)
		return fmt.Errorf("subcomando desconhecido: %q", args[0])
	}

	elo, err := AbrirEloCliente(dir)
	if err != nil {
		return err
	}
	ctx, cancela := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancela()
	out, err := elo.pedir(ctx, rota, corpo)
	if err != nil {
		return cliDestino.semModo(err)
	}
	j, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(j))
	return nil
}
