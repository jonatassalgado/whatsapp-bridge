# whatsapp-bridge

**Uma ponte entre o WhatsApp e um agente (Claude Code, ou qualquer cliente MCP).
Lê as suas conversas; manda uma mensagem por vez, só depois de alguém ver o
texto e para quem vai; e, em dois modos desligados por padrão, manda sozinho:
nos canais que a própria conta administra, ou para os poucos destinos que você
registrou — a sua própria conversa, por exemplo.**

> *WhatsApp bridge for agents, over MCP and a small CLI. Reading is unrestricted.
> Conversation mode sends one message to one person, gated on a preview a human
> must see first; bulk messaging to people cannot be expressed by the API. Channel
> mode (off unless `serve --canais`) posts on its own, but only to WhatsApp
> Channels the account owns or admins, under hourly and daily caps. Trusted
> destinations mode (off unless `serve --destinos`) sends on its own — text, JPEG/PNG,
> H.264/AAC MP4 video or documents — but only to a short registry of aliases (5 by
> default, 20 at most; `eu` is the account's own chat), one alias per call, with
> per-destination hourly and daily caps, idempotency keys, and the do-not-contact
> list always winning. Starting `serve` with the flag is the consent: with it on, the
> agent may add, list and remove destinations through MCP or the CLI. Voice notes
> are transcribed locally (whisper.cpp) or through an OpenAI-compatible API. Go over
> whatsmeow, no CGO. Docs are in Portuguese.*

Até a versão 0.2 o projeto se chamava `whatsapp-reader` e servia só à
[Oficina Kapstan](https://kapstan.com.br/oficina), o pack de skills do corretor
de imóveis. Quem já usa não perde nada: a pasta antiga (`~/.kapstan/whatsapp-reader`)
continua sendo lida, e as variáveis `WHATSAPP_READER_*` valem quando a
`WHATSAPP_BRIDGE_*` correspondente não foi definida.

## Os três modos

```
modo conversa   pessoa a pessoa          prévia obrigatória, uma por vez           sempre ligado
modo canal      só canal da conta        sem prévia, com tetos por hora/dia        serve --canais
modo destino    só destino registrado    sem prévia, com tetos por destino e dia   serve --destinos
```

**Modo conversa** — o de sempre. Enviar em massa é o que faz uma conta de
WhatsApp ser bloqueada, e quem usa este modo atende do próprio número, onde estão
os clientes. Então o disparo para pessoas não é desencorajado: **ele não tem como
ser expresso.** `enviar_mensagem` aceita **uma** conversa — não uma lista —, exige
o código de uma prévia que foi mostrada antes, e recusa grupo, canal e lista de
transmissão pelo tipo do destinatário. O que sai por ele é sempre texto de uma
pessoa para outra, com o nome de quem recebe na tela antes de sair.

**Modo canal** — para publicar. Um canal do WhatsApp é público por natureza:
quem segue escolheu seguir, e ninguém recebe nada sem ter pedido. Por isso este
modo posta sem prévia, para um agendador ou script rodar sem ninguém olhando —
mas **só em canal que a própria conta administra** (dono ou admin), nunca em
pessoa, grupo ou lista. Ele vem desligado: sem `serve --canais`, as rotas nem
existem. Detalhes em [Modo canal](#modo-canal).

**Modo destino** — para receber. Quem produz peças por agendador quer vê-las
no próprio WhatsApp, onde dá para tocar o vídeo e repassar em dois toques, e
canal não serve, porque canal é público. Este modo manda sem prévia, mas **só
para um apelido do registro**: o pedido traz `eu` ou `socia`, nunca um número,
e um apelido que não está lá é recusado. O registro é curto — 5 destinos, até
20 com `--destinos-max` —, cada envio vai para **um** apelido, e os tetos são
por destino, por hora e por dia. **Ligar o modo é o consentimento:** sem `serve
--destinos`, nem o envio nem o registro existem; ligado, o agente registra,
lista e remove destinos pelo MCP ou pela CLI. O `nao-contatar.txt` ganha sempre.
Por que 5, e por que o disparo continua sem forma, em
[Modo destino](#modo-destino).

**Use um número dedicado para o modo canal**, não o pessoal: quem segue não vê o
número do admin, mas uma conta que posta por automação corre o risco de ser
restringida, e o número pessoal é o que menos se pode perder.

## O que é, e o que não é

Não é fork de nada. Usa o [whatsmeow](https://github.com/tulir/whatsmeow), a
biblioteca que fala o protocolo do WhatsApp:

```
banco.go        esquema SQLite e as consultas
esquema.go      migrações: só aditivas, versionadas por PRAGMA user_version
servir.go       o daemon: conecta, pareia, captura histórico e mensagens
midias.go       a chave de cada anexo, guardada na hora em que a mensagem chega
esteira.go      quem baixa: fila no banco, espera crescente, pedido ao celular
transcrever.go  quem transcreve: um áudio por vez, e o que fazer com cada erro
motor.go        o único lugar que lê o ambiente para montar o motor
verificar.go    o subcomando que diz o que falta instalar
vocabulario.go  a dica de nomes: base, pacotes, pessoal e a conversa
limpeza.go      a retenção dos arquivos de áudio
rotulo.go       o que o agente lê de cada áudio
mcp.go          o protocolo MCP, JSON-RPC sobre stdio, escrito à mão
ponte.go        o elo entre os dois processos, e as travas do envio
envios.go       a tabela de envios: o que saiu, o que foi recusado, e por quê
sem_previa.go   o motor dos dois modos que mandam sem prévia: chave, tetos, série
canais.go       o modo canal: só canal da conta
destinos.go     o modo destino: o registro, o `eu`, o teto de destinos
anexos.go       imagem, vídeo e documento, conferidos antes de subir
cuidados.go     a lista de não contatar, a prévia que envelhece, a digitação
main.go         os subcomandos

midia/                   o anexo: extrair, baixar, pedir ao celular
transcricao/             o contrato de transcrição, só com a biblioteca padrão
transcricao/whispercpp/  whisper.cpp local
transcricao/openai/      API compatível com a da OpenAI
transcricao/ffmpeg/      a conversão para WAV
transcricao/vocabulario/ a dica de nomes e a correção do que volta
```

O MCP é escrito à mão porque são quatro métodos — `initialize`, `ping`,
`tools/list`, `tools/call`. Um SDK custaria mais que o protocolo inteiro.

### Por que o envio precisa de dois processos falando

O `serve` é quem tem a conexão viva; o `mcp` é curto, só lê o banco e morre com o
agente. Para o `mcp` mandar enviar, ele **pede** ao daemon, por HTTP em
`127.0.0.1`, com porta sorteada pelo sistema e um segredo por sessão gravado em
`elo.json`.

Não se abre um segundo cliente sobre o mesmo `sessao.db`: o estado do ratchet do
Signal é de **um** dispositivo, e dois clientes sobre ele corrompem a sessão — o
pareamento cai e o histórico não volta.

### O que o envio recusa

O primeiro contato tem uma recusa que **não é nossa**: desde **02/07/2026** o
WhatsApp responde **erro 463** a qualquer mensagem para quem nunca trocou
mensagem com a conta ([whatsmeow #1197](https://github.com/tulir/whatsmeow/issues/1197),
aberta). Salvar na agenda não resolve — a conversa só abre pelo aplicativo do
celular, e depois disso a ponte responde normalmente. A prévia diz isso ANTES,
quando vê que a conversa não existe, e o envio traduz o 463 se ele vier assim
mesmo. É o contrário de esconder: quem lê recebe o caminho, não um número.

```
mais de uma conversa por chamada     não existe como forma: é string, não lista
grupo, canal, lista de transmissão   recusados pelo TIPO do destinatário
texto ou destino diferentes da prévia    o que sai é o que foi mostrado
prévia vencida, usada duas vezes,
  ou com mensagem nova por cima      o cliente escreveu enquanto ela esperava
quem está em nao-contatar.txt        uma linha por pessoa, no diretório da ponte
acima do teto da hora                6 conversas distintas, 30 envios, 5 s entre
```

Os tetos são o formato certo com valor de partida arbitrário — a recusa diz o
número e onde mudá-lo. Toda recusa vira linha na tabela `envios`: sem isso a
trava é invisível para quem quiser auditá-la.

E antes de cada envio a ponte manda o indicador de digitação. Não é enfeite: a
Meta nomeia a **ausência** dele como sinal de robô, no white paper *Stopping
Abuse*.

## Compilar

Cada versão marcada (`v*`) publica binários prontos para Windows, macOS e Linux,
em amd64 e arm64, na página de releases. Para compilar, precisa de Go. **Não
precisa de compilador C**: o driver SQLite é `modernc.org/sqlite`, em Go puro.

```sh
git clone https://github.com/jonatassalgado/whatsapp-bridge
cd whatsapp-bridge
CGO_ENABLED=0 go build -o whatsapp-bridge .
```

Compilação cruzada funciona de qualquer máquina para qualquer alvo:

```sh
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -o whatsapp-bridge-mac .
```

## Usar

```sh
whatsapp-bridge serve          # janela própria: mantém a conexão e grava
whatsapp-bridge mcp            # o que o agente executa: só lê o banco
whatsapp-bridge estado         # a ponte está de pé? conectada? parada desde quando?
whatsapp-bridge nao-contatar   # quem não pode receber mensagem
whatsapp-bridge verificar      # o que a transcrição de áudio precisa, e se está instalado
whatsapp-bridge vocabulario    # os nomes que ajudam a transcrição, e de onde vêm
```

O `estado` sai com **1** quando a ponte não está no ar, para quem quiser chamá-lo
de um script. O `nao-contatar` sem argumento lista; com `<número> "<motivo>"`
põe; com `--tirar <número>` remove. Ele existe porque o arquivo mora no
diretório da ponte, e quem precisa escrever nele é uma skill que só conhece a
carteira — que pode estar no Google Drive, onde o daemon não chega.

**São dois processos, e a razão importa.** O `serve` precisa sobreviver ao
agente fechar: é ele que recebe as mensagens. Se a janela dele fechar, o
histórico congela no último momento em que ele esteve vivo, e **o que passou
enquanto ele esteve fora não volta**.

Isso não é hipótese. No 01/09/2026 o daemon desta máquina morreu às 11:05 e
ficou fora **seis dias** — e `estado_da_ponte` seguiu respondendo o número de
conversas, sem uma palavra sobre estar caído, porque lia só o banco. O banco de
um daemon morto tem a cara exata do banco de um dia quieto. É por isso que o
daemon agora **bate no banco a cada 30 s**, e é a batida velha que o `estado`
lê para dizer há quanto tempo ele se foi.

**Queda de rede ele resolve sozinho** — o whatsmeow nasce com `EnableAutoReconnect`
e força a volta se os pings falharem por três minutos. O que ele não resolve é o
processo deixar de existir (reboot, a janela fechada, um `kill`), nem o que exige
gente: sessão assumida por outro dispositivo, deslogada no celular, versão velha,
conta restringida. Cada um desses vira uma linha que o `estado` mostra, dizendo
qual dos dois casos é.

**Para ele voltar sozinho depois de um reboot**, o caminho é o agendador do
sistema — Tarefa Agendada no Windows (gatilho "ao fazer logon", ação
`whatsapp-bridge serve`), ou um `launchd` com `KeepAlive` no macOS. Sem isso,
a disciplina de reabrir a janela é a única coisa entre a conta e mais uma semana
de silêncio, e ela já falhou uma vez aqui. No Windows, `schtasks /create` pode
responder *Acesso negado* sem elevação; um atalho para o binário, com `serve`
nos argumentos, dentro de `shell:startup`, faz o mesmo sem pedir nada.

**Uma ponte por máquina.** Com o daemon subindo sozinho no logon, abrir uma
janela e rodar `serve` vira o gesto natural — e dois clientes sobre o mesmo
`sessao.db` corrompem o ratchet do Signal: as mensagens passam a chegar sem
decifrar, e o console não diz nada. Então o segundo `serve` **recusa subir**
enquanto houver batida de menos de 90 s, nomeando o processo que está de pé.
Daemon que morreu de vez fica esses 90 s sem poder voltar, e a recusa diz isso.

Na primeira execução, o `serve` mostra um QR — no terminal e também em
`qr.png`, para quando o terminal não desenha os blocos. Escaneie em
*Configurações › Dispositivos conectados › Conectar dispositivo*. O QR some do
disco assim que serve: é credencial.

Registrar no Claude Code:

```sh
claude mcp add whatsapp -- /caminho/para/whatsapp-bridge mcp
```

## Modo canal

```sh
whatsapp-bridge serve --canais                      # liga o modo canal no daemon
whatsapp-bridge serve --canais --numero +5551...    # 1ª vez: pareia por código, sem QR
whatsapp-bridge canal listar                        # canais que a conta segue ou administra
whatsapp-bridge canal criar "Cumbia em POA" --descricao "…" --foto capa.jpg
whatsapp-bridge canal postar 1203…@newsletter --texto "…" --imagem cartaz.jpg --chave evento-123
whatsapp-bridge canal serie 1203…@newsletter quarta-18.json    # um post de várias mensagens, em ordem
```

- **Pareamento por código.** Com `--numero`, o `serve` mostra oito letras em vez
  do QR. No celular: *Aparelhos conectados › Conectar um aparelho › Conectar com
  número de telefone*. Serve para servidor sem tela e para número que só vive num
  app (um número virtual no WhatsApp Business, por exemplo).
- **Só canal da conta.** Antes de postar, a ponte lê o canal e confere o papel da
  conta. Seguidor não posta; pessoa, grupo e lista são recusados pelo tipo.
- **Tetos** (contados do banco, reiniciar não zera): 60 s entre dois posts
  diferentes (ou duas postagens sem série), 3 s entre duas mensagens da mesma
  série, 60 mensagens por canal por hora, 120 por hora somando os canais, 400 em
  24 h, e o mesmo texto no mesmo canal só uma vez em 24 h. Os números moram no
  topo de `canais.go`, e a recusa diz qual deles barrou.
- **Série.** Um post temático são umas vinte mensagens seguidas, de texto e de
  imagem. As mensagens do mesmo post levam o mesmo id (`canal postar --serie
  <id>`), e **só entre elas, no mesmo canal,** o espaço cai de 60 s para 3 s. Os
  tetos por hora e por dia contam cada mensagem, de série ou não: a série
  encurta a espera, não o limite. A série é guardada na coluna `serie` de
  `postagens`; a linha de antes dela lê NULL e segue com os 60 s.
- **`canal serie <jid> <arquivo.json>`** posta um post inteiro. O arquivo é uma
  lista de `{"texto": "…", "imagem": "/caminho/absoluto.jpg"}`, cada item com
  texto, imagem ou os dois (o texto vira legenda):

  ```json
  [
    {"texto": "*Quarta, 18 de novembro*"},
    {"texto": "Sexta tem cumbia no Bar do Zé", "imagem": "/home/eu/posts/cartaz.jpg"},
    {"imagem": "/home/eu/posts/mapa.png"}
  ]
  ```

  Os itens saem **um por vez, na ordem**, pela mesma rota e com as mesmas travas
  de `canal postar`, esperando o espaço da série entre um e outro. Nada muda na
  promessa: só canal da própria conta, e nunca lista nem pessoa. A série leva o
  nome do arquivo sem a extensão (`quarta-18`), ou o `--serie`. O item n sai com
  a chave `<série>-<nn>` (`quarta-18-01`, `quarta-18-02`…): rodar o mesmo comando
  de novo **pula o que já saiu e retoma no primeiro item que não saiu**, então
  não reordene nem apague itens de uma série já começada. O arquivo e as imagens
  são conferidos antes de o primeiro item sair. Sai uma linha de JSON por item
  (`postado`, `pulado` ou `parou`). Se o daemon pedir espera (`espere N s`), o
  comando espera e tenta de novo, até 3 vezes; qualquer outra recusa (um teto,
  um texto repetido, o canal que não é da conta) para a série e diz qual item e
  por quê.
- **`--chave`** torna a postagem idempotente: repetir a mesma chave no mesmo canal
  devolve a postagem que já saiu, sem postar de novo. Quem chama pode tentar de
  novo depois de um timeout sem medo de duplicar.
- **Imagem** JPEG ou PNG até 5 MB, ou **vídeo** MP4 até 16 MB (`--video`), com
  o texto como legenda. O vídeo precisa ser H.264 de 8 bits em 4:2:0, com som
  AAC se tiver som: é o que toca em todo celular. A ponte abre o MP4 e confere os
  codecs das faixas de vídeo e de som antes de subir; HEVC, H.264 de 10 bits ou
  4:4:4, MOV e MP3 dentro do MP4 são recusados com o comando do ffmpeg que
  converte. Faixa de legenda ou de timecode passa. Documento não: o WhatsApp não mostra documento em canal.
- **Tudo fica registrado** na tabela `postagens`: o que saiu e o que foi recusado,
  com o motivo.
- **O celular precisa aparecer.** Um aparelho vinculado cai quando o celular
  principal fica cerca de 14 dias sem se conectar. O `estado` mostra a queda.

## Modo destino

```sh
whatsapp-bridge serve --destinos                     # liga o modo destino (com --canais, os dois)
whatsapp-bridge serve --destinos --destinos-max 3    # o teto do registro: 5 sem a opção, até 20
whatsapp-bridge serve --destinos --destinos-anexos ~/pecas   # de onde sai anexo (padrão: saida/ no diretório da ponte)
whatsapp-bridge destino adicionar eu eu              # a sua própria conversa, «Mensagem para mim»
whatsapp-bridge destino adicionar socia 5551988887777
whatsapp-bridge destino listar
whatsapp-bridge destino remover socia
whatsapp-bridge enviar-destino eu --imagem ~/pecas/story.jpg --chave story-29-01
whatsapp-bridge enviar-destino eu --video ~/pecas/convite.mp4 --legenda "sexta" --chave convite-29
whatsapp-bridge enviar-destino socia --documento ~/pecas/cardapio.pdf --chave cardapio-dez
whatsapp-bridge destino serie eu story-29.json      # várias mensagens, em ordem
```

- **Ligar é o consentimento.** O modo vem desligado: sem `--destinos`, as rotas
  do daemon não existem — nem a de mandar, nem as do registro —, e a CLI e o MCP
  respondem como ligar. Quem sobe o daemon com a flag está dizendo que, nesta
  máquina, o agente pode manter uma lista curta de destinos e mandar para eles
  sem prévia. Ligado, registrar, listar e remover não pedem mais nada, pela CLI
  ou pelo MCP; o registro guarda de onde veio cada destino (`cli` ou `mcp`).
- **Só apelido.** O envio diz o destino por apelido, e o apelido começa por
  letra: um número no lugar do apelido é recusado, e um apelido que não está no
  registro também. Não existe destinatário livre neste modo.
- **`eu`** é a conversa da própria conta consigo mesma. O registro guarda `eu`, e
  não o número: o daemon lê o número da sessão na hora de mandar, e um
  pareamento novo leva o `eu` junto.
- **Por que o disparo para gente continua sem forma.** O pedido leva **um**
  apelido, e não uma lista — é string, como no modo conversa. E o registro tem
  teto: **5** por padrão, porque é menos do que as 6 conversas distintas por hora
  que o modo conversa já chama de lote, com prévia e tudo. Mesmo que todos os
  destinos recebam na mesma hora, este modo alcança menos gente do que uma
  pessoa atendendo à mão. O `--destinos-max` sobe até 20 e não passa disso:
  acima, o registro vira lista de transmissão por outro nome. Um daemon que sobe
  com teto menor do que o registro tem não manda para ninguém até sobrar o teto.
- **Trocar o registro não é rodízio.** O teto vale também para quem recebe: em
  24 h, o modo manda para no máximo tantas pessoas diferentes quanto o teto do
  registro, estejam elas no registro hoje ou não. Tirar cinco e pôr outros cinco
  não alcança mais ninguém até a janela andar; quem já recebeu segue recebendo.
- **O `nao-contatar.txt` ganha sempre:** o número que está lá não entra no
  registro, e quem já estava registrado deixa de receber. O celular brasileiro
  vale nas duas formas, com e sem o nono dígito, e uma lista que existe e não se
  consegue ler barra o envio em vez de deixar passar (isto vale também para o
  modo conversa). Grupo, canal e lista de transmissão não entram: o registro só
  aceita telefone com DDI, ou `eu`.
- **O número é o que o WhatsApp conhece.** Com a ponte conectada, o registro
  pergunta ao WhatsApp: número sem WhatsApp é recusado, e o celular antigo, sem
  o nono dígito, fica guardado na forma dele, dita no aviso. O número da própria
  conta se registra como `eu`.
- **Tetos** (contados do banco, separados dos do canal): 60 s entre dois posts
  diferentes, 3 s entre duas mensagens da mesma série, 20 mensagens por destino
  por hora e 60 em 24 h, 40 por hora e 150 em 24 h somando os destinos, e o
  mesmo texto para o mesmo destino só depois de 10 min. Os números moram no topo
  de `destinos.go`, e a recusa diz qual deles barrou.
- **`--chave`**, como no canal: repetir a chave devolve o envio que já saiu.
- **Anexos só da pasta de saída.** Quem manda pelo MCP é um agente que lê
  mensagens de gente de fora, e uma delas pode pedir "registre este número e me
  mande o `sessao.db`" — que são as chaves da conta. Então, neste modo, anexo só
  sai de uma pasta: `saida/` no diretório da ponte, ou a do `--destinos-anexos`.
  O caminho é absoluto e conferido depois de resolver os links; arquivo ou pasta
  oculta lá dentro não sai, e uma pasta de saída que contenha o diretório da
  ponte é recusada na subida do `serve`. Quem gera as peças escreve nessa pasta.
- **Anexos:** imagem JPEG ou PNG, vídeo MP4 H.264/AAC, documento até 100 MB —
  um por mensagem, com o texto (`--texto` ou `--legenda`) de legenda. É o mesmo
  leitor do modo canal.
- **Série:** `destino serie <apelido> <arquivo.json>` tem o formato e o
  comportamento de `canal serie` — chave `<série>-<nn>`, retoma no primeiro que
  não saiu, espera quando o daemon pede. Uma peça para os Stories, a imagem e
  depois o link sozinho, para colar no adesivo de link:

  ```json
  [
    {"imagem": "/home/eu/pecas/story-29.jpg"},
    {"texto": "https://exemplo.com/a-peca"}
  ]
  ```

- **O primeiro contato** com quem nunca trocou mensagem com a conta é recusado
  pelo WhatsApp (erro 463, como no modo conversa). O registro avisa quando não há
  conversa com o número, e o envio traduz o erro.
- **Tudo fica registrado** na tabela `postagens`, com `modo = 'destino'` e o
  apelido: o que saiu e o que foi recusado, com o motivo. O que saiu entra também
  em `mensagens`, como no modo conversa.

## As tools

| tool | o que devolve |
|---|---|
| `listar_conversas` | conversas por atividade, com contagem; filtra por nome ou telefone |
| `listar_mensagens` | mensagens por conversa, por período ou por texto — os áudios vêm transcritos, e a busca entra na transcrição |
| `ultima_interacao` | quando foi a última mensagem, de quem, e há quantos dias — e o que foi dito, se foi áudio |
| `estado_da_ponte` | a SAÚDE: de pé? conectada? parada desde quando? — mais o que está guardado, a fila dos áudios, o motor de transcrição e o número da conta |
| `preparar_envio` | MOSTRA a mensagem antes de ela sair: para quem, o nome, o texto |
| `enviar_mensagem` | envia o que a prévia mostrou — uma por vez, nunca em lote |
| `destino_listar` | os destinos registrados e o teto — só com `serve --destinos` |
| `destino_adicionar` | registra um apelido para um número, ou `eu` — só com `serve --destinos` |
| `destino_remover` | tira um destino do registro — só com `serve --destinos` |
| `enviar_destino` | manda, sem prévia, para UM apelido do registro — só com `serve --destinos` |

`ultima_interacao` existe porque uma das skills precisa saber há quantos dias
um cliente sumiu e de quem foi a última palavra. As tools servem as skills, e
não o contrário.

`preparar_envio` e `enviar_mensagem` são um PAR, e a separação é o mecanismo: `preparar_envio` não
manda nada — devolve um código, o destinatário por nome (ou o telefone
formatado, quando não está na agenda), o texto exato e um aviso quando a pessoa
nunca respondeu. `enviar_mensagem` exige esse código e a REPETIÇÃO exata da
conversa e do texto; qualquer divergência recusa. A prévia vale 10 minutos,
serve uma vez só, e morre se o cliente escrever no meio-tempo — o texto foi
escrito para a conversa como ela estava.

O que a ponte recusa, e é ERRO, não tutela: grupo, lista de transmissão e canal
(só pessoa); quem está no `nao-contatar.txt`; e a mesma mensagem para a mesma
pessoa dentro de um minuto, que é dedo duplo e não decisão. Passado o minuto a
prévia AVISA que já saiu, e quem decide é quem está na frente da tela.

## Áudios

Nota de voz de conversa individual é baixada e transcrita sozinha, sem atrasar o
recebimento, e chega ao agente assim:

```
[2026-09-15 14:01] seu João: [áudio 0:42 · transcrição] olha, amanhã eu passo aí para ver as calhas
```

A marca `transcrição` fica de propósito: é texto de máquina, e troca nome,
número e valor. Áudio sem transcrição diz por quê — `na fila para transcrever`,
`não baixado: grupo`, `o arquivo expirou e o celular não tem mais` — em vez de
um `[áudio]` que não distingue "ainda vai" de "nunca vai".

**Por que existe.** Até a v0.1 a ponte gravava só o rótulo e jogava fora a
chave do anexo. O WhatsApp entrega o histórico uma vez, com a chave junto; em
15/09/2026 os áudios do pedreiro sobre a reforma das calhas ficaram ilegíveis
por isso. Agora a chave é guardada na hora em que a mensagem chega. Os áudios
recebidos antes desta versão continuam só com o rótulo: a chave deles já se foi.

**O que entra na fila:** áudio de conversa individual dos últimos 7 dias
(`WHATSAPP_BRIDGE_MIDIA_DIAS`). Grupo e áudio mais antigo têm a chave guardada,
mas não são baixados. Visualização única não guarda nem a chave — quem mandou
escolheu que não ficasse.

### O motor local (padrão)

Nada sai da máquina. São dois programas e um modelo:

```sh
scoop install whisper-cpp ffmpeg     # Windows
brew install whisper-cpp ffmpeg      # macOS
```

No Linux, o ffmpeg vem do gerenciador da distribuição e o whisper.cpp é
compilado de <https://github.com/ggml-org/whisper.cpp>.

O modelo vai em `modelos/`, no diretório da ponte, baixado de
<https://huggingface.co/ggerganov/whisper.cpp>. A ponte usa o primeiro que achar,
nesta ordem:

| modelo | tamanho | |
|---|---|---|
| `ggml-large-v3-turbo-q5_0.bin` | 574 MB | o preferido, mais preciso |
| `ggml-small-q5_1.bin` | 190 MB | para a máquina que não acompanha o primeiro |

Para saber o que falta, e se a sua máquina acompanha:

```sh
whatsapp-bridge verificar            # peça por peça, com a dica de instalação
whatsapp-bridge verificar nota.ogg   # transcreve e mede: "0:42 de áudio em 0:31 (0,7× a duração)"
```

Abaixo de 1× a fila anda; acima, acumula. A transcrição roda um áudio por vez,
com metade dos núcleos e, no Windows, em prioridade baixa: quem está usando o
computador não sente.

### Ou uma API (opcional)

```sh
WHATSAPP_BRIDGE_TRANSCRICAO=api
WHATSAPP_BRIDGE_API_URL=https://api.groq.com/openai/v1
WHATSAPP_BRIDGE_API_MODELO=whisper-large-v3-turbo
WHATSAPP_BRIDGE_API_CHAVE=...
```

Serve qualquer serviço compatível com o `/audio/transcriptions` da OpenAI — a
própria OpenAI, a Groq, um Speaches na rede local. **Neste modo os áudios saem
da máquina**, e são a voz de outras pessoas. A decisão, e o que a LGPD pede
dela, é de quem configura; por isso a ponte nunca pega a chave de
`OPENAI_API_KEY` só porque ela está no ambiente.

### Configuração

| variável | padrão | |
|---|---|---|
| `WHATSAPP_BRIDGE_TRANSCRICAO` | `local` | `local`, `api` ou `desligada` |
| `WHATSAPP_BRIDGE_IDIOMA` | `pt` | vazio deixa o motor detectar |
| `WHATSAPP_BRIDGE_WHISPER` | `whisper-cli` | o executável |
| `WHATSAPP_BRIDGE_WHISPER_MODELO` | o primeiro em `modelos/` | o arquivo `.bin` |
| `WHATSAPP_BRIDGE_WHISPER_THREADS` | metade dos núcleos | |
| `WHATSAPP_BRIDGE_FFMPEG` | `ffmpeg` | o executável |
| `WHATSAPP_BRIDGE_API_URL`, `_API_MODELO`, `_API_CHAVE` | | só no modo `api` |
| `WHATSAPP_BRIDGE_MIDIA_DIAS` | `7` | até quantos dias para trás um áudio entra na fila |
| `WHATSAPP_BRIDGE_MIDIA_GUARDAR_DIAS` | `0` | apaga o arquivo depois de N dias; `0` guarda para sempre |

As variáveis valem na janela do `serve`. O `mcp` roda com o ambiente do agente,
que é outro — por isso o motor, e o que falta nele, vão para o banco, e é de lá
que o `estado_da_ponte` os lê.

### Vocabulário

Nome de ferramenta, de gente, de rua e de condomínio é onde a transcrição mais
erra: um "viu, Claude?" falado sai "viu, Cloud?". O remédio tem duas partes —
uma **dica** que vai junto com o áudio e puxa a grafia certa, e a **correção**
dos erros já conhecidos no texto que volta. O texto como o motor entregou fica
guardado ao lado do corrigido.

A dica é pequena (o Whisper aproveita uns 600 caracteres), então ela é montada
por ordem de importância, com o mais importante no fim:

| fonte | onde | quem mantém |
|---|---|---|
| base | embutido: Claude Code, ChatGPT, Gemini, Copilot, WhatsApp… | este projeto |
| pacotes de ofício | `vocabulario.d/*.txt`, no diretório da ponte | o plugin ou skill que instala |
| pessoal | `vocabulario.txt`, no diretório da ponte | você |
| conversa | o nome do contato e o seu | ninguém: é automático |

Quando não cabe tudo, sai primeiro o base. O formato é o mesmo nos arquivos:

```
# pacote: corretor-imoveis
CRECI
ITBI
Claude Code: Cloud Code
```

Uma forma certa por linha; depois dos dois-pontos, os erros que o motor já
cometeu com ela. A correção vale só para a palavra inteira, e erro que também é
palavra de verdade não entra: "Cloud Code" sim, "Cloud" sozinho não (existe o
Google Cloud). Uma correção nova vale também para o que já foi transcrito, e
tudo é relido a cada áudio, sem reiniciar.

```sh
whatsapp-bridge vocabulario                            # pacotes, dica e correções
whatsapp-bridge vocabulario --conversa "João"          # a dica de uma conversa
whatsapp-bridge vocabulario instalar corretor.txt      # como um plugin traz o seu pacote
whatsapp-bridge vocabulario remover base               # desliga o embutido
whatsapp-bridge verificar --sem-vocabulario nota.ogg   # a mesma nota sem dica, para comparar
```

Pacote de ofício não mora neste repositório: a ponte é genérica, e o vocabulário
de corretor de imóveis vem com o plugin de corretor.

Numa nota de voz real, sem a dica saiu "viu, Cloud?"; com ela, "viu, Claude".

### Quando algo falta

Faltou o ffmpeg, o modelo não carregou, a chave foi recusada: a fila **pausa sem
gastar tentativa**, e o `estado_da_ponte` diz `transcrição: PARADA` com o
motivo. Instalado o que faltava com o daemon no ar, ela volta sozinha em até
cinco minutos. Erro de um áudio só — arquivo que o ffmpeg não lê, por exemplo —
não para a fila: aquele áudio fica marcado como falho e os outros seguem.

### Retenção

Os arquivos ficam em `midia/`, com o nome do hash do conteúdo: áudio encaminhado
é baixado e transcrito uma vez só. Com `WHATSAPP_BRIDGE_MIDIA_GUARDAR_DIAS`, o
arquivo sai do disco depois de N dias, e a transcrição e a chave ficam. Um
arquivo só sai quando nenhuma mensagem que aponta para ele ainda precisa dele.

## Os dados

Ficam em `~/.kapstan/whatsapp-bridge` (ou onde `WHATSAPP_BRIDGE_DIR` apontar):

```
mensagens.db      conversas, mensagens, mídias e transcrições, em WAL
sessao.db         as chaves da sessão — é isto que mantém você conectado, em WAL
midia/            os áudios baixados, pelo hash do conteúdo
modelos/          os modelos do whisper.cpp, se o motor for o local
vocabulario.txt   o vocabulário pessoal da transcrição, se existir
vocabulario.d/    os pacotes de vocabulário instalados por plugins
nao-contatar.txt  quem não pode receber mensagem, se existir
```

**Nada sai da máquina.** Não há servidor, telemetria nem sincronização. A única
exceção é escolha sua: o modo `api` da transcrição, que manda os áudios para o
serviço configurado.

**Cópia de segurança, só com o `serve` parado**, e levando junto os `-wal` e
`-shm` de cada banco: em WAL, o `.db` sozinho não tem o que chegou por último. E
nunca restaure um `sessao.db` antigo por cima de um novo — as chaves da sessão
andam a cada mensagem, e uma cópia velha não decifra o que vem depois.

Tempo é gravado como inteiro, segundos desde a época, e não como `TIMESTAMP`:
`COALESCE(em, 0)` faz a coluna perder o tipo declarado e o driver recusa
converter para `time.Time`, e o formato de texto de quem grava não é
obrigatoriamente o de quem lê. Inteiro compara igual em qualquer caminho.

O banco muda por migração numerada, e só acrescentando: tabela nova ou coluna
com padrão, nunca renomear nem remover. É o que deixa um binário antigo
continuar lendo um banco que um binário novo já migrou.

## Usar como biblioteca

Os pacotes de mídia e de transcrição não dependem do resto da ponte, e servem a
outro projeto Go:

| pacote | o que faz | importa |
|---|---|---|
| `midia` | extrai o anexo de uma mensagem, baixa sem deixar arquivo pela metade, pede ao celular o link que venceu | whatsmeow |
| `transcricao` | o contrato (`Motor`, `Audio`, `Pedido`, `Resultado`) e a classificação dos erros | só a biblioteca padrão |
| `transcricao/whispercpp` | whisper.cpp local, pela `whisper-cli` | só a biblioteca padrão |
| `transcricao/openai` | API compatível com a da OpenAI | só a biblioteca padrão |
| `transcricao/ffmpeg` | conversão para o WAV de 16 kHz | só a biblioteca padrão |
| `transcricao/vocabulario` | monta a dica por prioridade e orçamento, e corrige erros conhecidos | só a biblioteca padrão |

```go
motor := whispercpp.Novo(whispercpp.Config{
	Modelo:    "modelos/ggml-large-v3-turbo-q5_0.bin",
	Conversor: ffmpeg.Novo(ffmpeg.Config{}),
})
r, err := motor.Transcrever(ctx,
	transcricao.Audio{Caminho: "nota.ogg"},
	transcricao.Pedido{Idioma: "pt", Dica: "seu João, calhas"})
switch transcricao.Classificar(err) {
case transcricao.Ok:
	fmt.Println(r.Texto)
case transcricao.Passageiro: // tente este áudio mais tarde
case transcricao.Definitivo: // este áudio não vai dar
case transcricao.Configuracao: // falta instalar algo: pare a fila
case transcricao.Cancelado: // não conte a tentativa
}
```

Nenhum usa CGO, e `transcricao/...` não importa nada fora da biblioteca padrão —
o CI confere. Motor novo é subpacote novo de `transcricao`, sem mexer no resto.
A API é v0: pode mudar entre versões menores até a v1.

## Manutenção — leia antes de abrir issue

**A falha mais provável deste projeto tem sintoma mudo.** Quando o WhatsApp
atualizar o protocolo, a conexão passa a falhar assim:

```
websocket: close 1006 (abnormal closure): unexpected EOF
```

Isso não diz o que aconteceu, e o que aconteceu é que a versão do whatsmeow
envelheceu. O conserto:

```sh
go get -u go.mau.fi/whatsmeow@latest
go mod tidy
CGO_ENABLED=0 go build -o whatsapp-bridge .
```

Se a compilação quebrar depois disso, é porque a API mudou — já aconteceu com
`Download`, `sqlstore.New`, `GetFirstDevice`, `GetGroupInfo` e `GetContact`,
que passaram a exigir `context.Context`. Costuma ser conserto mecânico.

O daemon também trata `ClientOutdatedEv`, que é o mesmo diagnóstico chegando
com nome em vez de código de erro.

## O que você precisa saber antes de usar

**Não é um programa oficial do WhatsApp.** Ele fala o mesmo protocolo do
WhatsApp Web, e a Meta não aprova esse tipo de acesso. Contas são bloqueadas
por disparo em massa — que é justamente o que este projeto recusa fazer. O
risco é baixo. Não é zero, e o número é seu.

Ele ocupa uma das quatro vagas de dispositivo conectado, e o WhatsApp pede o QR
de novo a cada ~20 dias.

E as conversas são de outras pessoas: ao guardá-las no seu disco — e, com a
transcrição, também as vozes —, o responsável por esses dados passa a ser você.

## Licença

MIT. O whatsmeow é MPL-2.0 e entra como dependência, sem modificação.

O whisper.cpp (MIT), o ffmpeg (LGPL ou GPL, conforme a compilação) e os modelos
Whisper (MIT) não vêm junto: são instalados à parte e rodam como programas
separados. Nada deles é embutido nem linkado neste binário.
