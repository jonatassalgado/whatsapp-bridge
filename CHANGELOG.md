# Mudanças

O formato segue o [Keep a Changelog](https://keepachangelog.com/pt-BR/1.1.0/), e
as versões, o [SemVer](https://semver.org/lang/pt-BR/). Até a v1, uma versão
menor pode mudar a API dos pacotes.

## [0.4.0] — 2026-11-29

### Novo

- **Modo destino (destinos confiáveis).** Um terceiro modo, desligado por
  padrão, que manda sem prévia, mas só para um apelido de um registro curto:
  `eu` (a conversa da própria conta) ou um número com DDI. Liga com `serve
  --destinos`, e ligar é o consentimento: com ele, o agente registra, lista e
  remove destinos pelo MCP (`destino_adicionar`, `destino_listar`,
  `destino_remover`) ou pela CLI (`destino adicionar|listar|remover`), e manda
  com `enviar_destino` / `enviar-destino`. Sem a flag, nenhuma rota do modo
  existe, nem as do registro.
- O registro tem teto: 5 destinos, ajustável com `serve --destinos-max` até 20,
  e o mesmo teto vale para as pessoas diferentes alcançadas em 24 h — trocar o
  registro não vira rodízio. O envio leva um apelido por chamada, e número solto
  é recusado. O `nao-contatar.txt` ganha no registro e no envio. Tetos por
  destino (20 por hora, 60 em 24 h), somados (40 por hora, 150 em 24 h), 60 s
  entre posts e 3 s dentro de uma série, e a mesma `--chave` devolve o que já
  saiu.
- No modo destino, anexo só sai da pasta de saída (`saida/` no diretório da
  ponte, ou `serve --destinos-anexos <pasta>`), conferida depois de resolver os
  links e sem arquivo oculto: a sessão e o resto do disco não têm como sair.
- O registro pergunta ao WhatsApp pelo número: sem WhatsApp é recusado, e o
  celular sem o nono dígito fica na forma que o WhatsApp conhece.
- `destino serie <apelido> <arquivo.json>`, no formato de `canal serie`.
- **Vídeo**, nos dois modos sem prévia: `--video` e `"video"` na série. Só MP4
  com H.264 de 8 bits (Baseline, Main ou High) e AAC, até 16 MB, conferido caixa
  a caixa antes de subir; o que não toca em todo celular é recusado com o
  comando do ffmpeg que converte. Os testes usam vídeos de verdade, feitos pelo
  ffmpeg, em `testdata/video`.
- **Documento** no modo destino (`--documento`, até 100 MB). O canal não aceita:
  o WhatsApp não mostra documento em canal.
- `--legenda`, o mesmo que `--texto`, em `canal postar` e `destino enviar`.

### Mudou

- O modo canal e o modo destino passam pelo mesmo motor (`sem_previa.go`): a
  chave, os tetos, o espaço da série, os anexos e o registro em `postagens`
  são um caminho só. Os números do canal não mudaram, e cada modo conta só as
  próprias postagens.
- Migração 5, só aditiva: a tabela `destinos`, e em `postagens` as colunas
  `modo`, `apelido`, `video` e `documento`. Uma linha gravada pela 0.3, sem
  `modo`, conta como canal, e um binário 0.3 ainda no ar segue gravando.

### Corrigido

- O `nao-contatar.txt` passa a barrar o celular brasileiro nas duas formas (com
  e sem o nono dígito), e a barrar tudo quando existe e não se consegue ler — uma
  linha de mais de 64 KB fazia o resto da lista ser ignorado. Vale também para o
  modo conversa.

- Dois testes da esteira com workers usavam o dia fixo do cenário para a
  mensagem e o relógio de verdade para a janela: passados os 7 dias, a nota de
  voz nascia "antiga" e o teste falhava.

## [0.3.1] — 2026-11-17

### Novo

- **Série no modo canal.** Um post temático, de umas vinte mensagens de texto e
  imagem, sai numa rodada só. `canal postar` ganha `--serie <id>`: entre duas
  mensagens da mesma série, no mesmo canal, o espaço é de 3 s; entre posts
  diferentes, ou sem série, segue 60 s. A série fica na coluna nova `serie` da
  tabela `postagens` (migração 4, só aditiva: o banco da 0.3.0 abre, e um
  binário 0.3.0 ainda no ar continua gravando nele).
- **`canal serie <jid> <arquivo.json>`** posta, um por vez e na ordem, os itens
  `{"texto", "imagem"}` do arquivo, pela mesma rota e com as mesmas travas de
  `canal postar`. A série é o nome do arquivo (ou `--serie`) e o item n leva a
  chave `<série>-<nn>`: rodar de novo pula o que já saiu e retoma no primeiro que
  não saiu. Espera e tenta de novo quando o daemon pede espaço (até 3 vezes);
  qualquer outra recusa para a série, dizendo o item e o motivo. Uma linha de
  JSON por item.
- `canal --help` mostra a ajuda do modo canal.

### Mudou

- Os tetos do modo canal subiram, contando mensagens: 60 por canal por hora (eram
  4), 120 por hora somando os canais (eram 12) e 400 em 24 h (eram 40). O mesmo
  texto no mesmo canal segue só uma vez em 24 h, e a série encurta o espaço, não
  os tetos.
- A recusa de espaço agora diz os segundos que faltam, arredondados para cima
  (`espere 42 s`), para quem chama esperar o que basta.

## [0.3.0] — 2026-11-13

### Novo

- **Modo canal**, desligado por padrão (`serve --canais`): `canal listar`,
  `canal criar` e `canal postar` publicam sozinhos, sem prévia, só em canais que a
  própria conta administra. Tetos contados do banco (60 s entre postagens, 4 por
  canal por hora, 12 por hora, 40 em 24 h, sem repetir texto em 24 h), `--chave`
  idempotente, imagem JPEG/PNG com legenda, e a tabela `postagens` com o que saiu
  e o que foi recusado.
- **Pareamento por código**: `serve --numero <telefone>` mostra oito letras para
  digitar no celular, em vez do QR.

### Mudou

- O projeto passa a se chamar **whatsapp-bridge** (`github.com/jonatassalgado/whatsapp-bridge`),
  uma ponte geral para agentes. O binário e o módulo trocam de nome; as variáveis
  passam a `WHATSAPP_BRIDGE_*`, e as `WHATSAPP_READER_*` ainda valem quando a nova
  não foi definida. A pasta padrão passa a `~/.whatsapp-bridge`, mas quem já tem
  `~/.kapstan/whatsapp-reader` continua nela, sem parear de novo.
- O modo conversa não muda: uma pessoa por vez, com prévia, e canal continua
  recusado nele.

## [0.2.0] — 2026-09-16

### Novo

- Os áudios de conversa individual são baixados e transcritos pelo daemon, sem
  atrasar o recebimento: whisper.cpp local por padrão, ou uma API compatível com
  a da OpenAI, por escolha explícita.
- `listar_mensagens` mostra a transcrição (`[áudio 0:42 · transcrição] …`) e
  busca dentro dela; áudio sem transcrição diz por quê.
- `ultima_interacao` traz o que foi dito quando a última mensagem é um áudio.
- `estado_da_ponte` mostra a fila dos áudios, o motor de transcrição e o que o
  impede de andar.
- Subcomando `verificar [arquivo]`: o que falta instalar, e quanto a máquina
  demora para transcrever.
- Vocabulário em camadas para a transcrição: um pacote base embutido (agentes
  de IA e WhatsApp), pacotes de ofício instalados por plugin em
  `vocabulario.d/`, o `vocabulario.txt` pessoal e o nome do contato. A dica
  respeita um orçamento, os erros conhecidos são corrigidos, e uma correção
  nova vale para as transcrições antigas. Subcomando `vocabulario` e
  `verificar --sem-vocabulario`.
- Retenção opcional dos arquivos de áudio (`WHATSAPP_READER_MIDIA_GUARDAR_DIAS`),
  sem perder transcrição nem chave.
- Pacotes importáveis: `midia`, `transcricao`, `transcricao/whispercpp`,
  `transcricao/openai`, `transcricao/ffmpeg`, `transcricao/vocabulario`.
- CI nos três sistemas, com detector de corrida, staticcheck, govulncheck e as
  regras de dependência entre os pacotes.
- Binários prontos a cada versão marcada, pelo GoReleaser.
- **Uma ponte por máquina:** o `serve` recusa subir enquanto outro daemon
  estiver batendo, e nomeia o processo. Dois clientes sobre o mesmo `sessao.db`
  corrompem o ratchet do Signal — o pid já ia na batida, faltava compará-lo.

### Corrigido

- O `sessao.db` abria sem `busy_timeout` nem WAL: numa rajada de mensagens
  atrasadas, parte delas saía sem decifrar (`SQLITE_BUSY`).
- As mensagens de conversa temporária vindas do histórico eram descartadas como
  vazias — texto e áudio.
- `serve` e `mcp` subindo juntos num banco novo podiam falhar com `SQLITE_BUSY`
  ao ligar o WAL.

### Mudou

- O banco ganhou migrações numeradas (`PRAGMA user_version`), só aditivas: um
  binário antigo continua lendo um banco migrado. A segunda guarda, em cada
  transcrição, o texto bruto do motor e a dica que foi junto.

## [0.1.0]

- Primeira versão marcada: leitura das conversas por MCP, envio de uma mensagem
  por vez com prévia obrigatória, e o diagnóstico da ponte pela batida no banco.
