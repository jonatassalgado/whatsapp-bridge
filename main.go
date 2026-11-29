package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

/* Um binário, dois modos. `serve` fica vivo e grava; `mcp` é curto e só lê.
   Dois processos porque a conexão precisa sobreviver ao Claude Code fechar —
   e um processo só, morrendo junto, perderia tudo que chegasse depois. */

func dirPadrao() string {
	casa, err := os.UserHomeDir()
	if err != nil {
		return ".whatsapp-bridge"
	}
	// Até a 0.2 o projeto se chamava whatsapp-reader e morava aqui. Quem já
	// pareou continua na pasta antiga: trocar de pasta seria parear de novo e
	// perder o histórico.
	antiga := filepath.Join(casa, ".kapstan", "whatsapp-reader")
	if _, err := os.Stat(antiga); err == nil {
		return antiga
	}
	return filepath.Join(casa, ".whatsapp-bridge")
}

// As variáveis WHATSAPP_READER_* do nome antigo valem quando a nova não foi
// definida: a configuração de quem já usa não quebra com a troca de nome.
func herdarAmbienteAntigo() {
	for _, kv := range os.Environ() {
		nome, valor, _ := strings.Cut(kv, "=")
		if resto, ok := strings.CutPrefix(nome, "WHATSAPP_READER_"); ok {
			if _, tem := os.LookupEnv("WHATSAPP_BRIDGE_" + resto); !tem {
				os.Setenv("WHATSAPP_BRIDGE_"+resto, valor)
			}
		}
	}
}

func main() {
	herdarAmbienteAntigo()
	dir := os.Getenv("WHATSAPP_BRIDGE_DIR")
	if dir == "" {
		dir = dirPadrao()
	}

	cmd := ""
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}

	switch cmd {
	case "serve":
		o, err := lerOpcoesServir(os.Args[2:])
		if err == nil {
			err = Servir(dir, o)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "erro:", err)
			os.Exit(1)
		}
	case "mcp":
		if err := Mcp(dir); err != nil {
			fmt.Fprintln(os.Stderr, "erro:", err)
			os.Exit(1)
		}
	case "estado":
		if err := Estado(dir); err != nil {
			fmt.Fprintln(os.Stderr, "erro:", err)
			os.Exit(1)
		}
	case "nao-contatar":
		if err := NaoContatar(dir, os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "erro:", err)
			os.Exit(1)
		}
	case "canal":
		if err := Canal(dir, os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "erro:", err)
			os.Exit(1)
		}
	case "destino", "enviar-destino":
		args := os.Args[2:]
		if cmd == "enviar-destino" {
			args = append([]string{"enviar"}, args...)
		}
		if err := Destino(dir, args); err != nil {
			fmt.Fprintln(os.Stderr, "erro:", err)
			os.Exit(1)
		}
	case "verificar":
		if err := Verificar(dir, os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "erro:", err)
			os.Exit(1)
		}
	case "vocabulario":
		if err := Vocabulario(dir, os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "erro:", err)
			os.Exit(1)
		}
	default:
		fmt.Println(`whatsapp-bridge ` + versaoAtual() + ` · as suas conversas, no seu computador

  serve          mantém a conexão viva e grava o que chega
                 --numero <telefone> pareia por código, sem QR
                 --canais liga o modo canal (postagem sem prévia, só em canal da conta)
                 --destinos liga o modo destino (envio sem prévia, só para destinos registrados);
                 --destinos-max <n> muda o teto do registro (5; até 20);
                 --destinos-anexos <pasta> é de onde sai anexo (saida/ aqui)
  canal          lista, cria e posta em canais, e posta uma série (precisa do serve --canais)
  destino        registra, lista e remove destinos, e manda para um deles (precisa do serve --destinos)
  enviar-destino o mesmo que destino enviar
  mcp            serve as tools para o agente (lê o banco)
  estado         diz se a ponte está de pé, conectada, e desde quando parou
  nao-contatar   quem não pode receber mensagem: sem argumento lista;
                 <número> "<motivo>" põe; --tirar <número> remove
  verificar      o que a transcrição de áudio precisa e se está instalado;
                 com um arquivo, transcreve e mede a velocidade
                 (--sem-vocabulario compara sem a dica)
  vocabulario    os nomes que ajudam a transcrição: mostra a dica;
                 instalar <arquivo> e remover <pacote> cuidam dos pacotes

  Ele LÊ sempre, e manda UMA por vez — com você vendo o texto e para quem
  vai, antes de sair. Disparo em massa não existe aqui: não há como pedir.
  Sem prévia, só com a flag do modo: em canal da conta, ou para os poucos
  destinos do registro.

  os dados ficam em ` + dir + `
  outro lugar: variável WHATSAPP_BRIDGE_DIR`)
	}
}
