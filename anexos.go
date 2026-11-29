package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

/* OS ANEXOS do que sai sem prévia, num lugar só para os dois modos: imagem,
   vídeo e documento. Cada um é conferido ANTES de subir — um arquivo errado
   não pode virar uma mensagem que o WhatsApp mostra quebrada, sem que ninguém
   esteja olhando para ver.

   O vídeo é o caso delicado. O WhatsApp aceita subir quase qualquer coisa como
   vídeo, e depois o celular não toca: o que toca em todo aparelho é MP4 com
   vídeo H.264 de 8 bits em 4:2:0 (perfis Baseline, Main ou High) e, se houver
   som, AAC. Então a ponte abre as caixas do MP4 (só a biblioteca padrão: são
   caixas de tamanho e tipo) e confere os codecs das faixas de vídeo e de som.
   HEVC, VP9, H.264 de 10 bits ou 4:4:4, MOV do iPhone e MP3 dentro de MP4 são
   recusados com o comando do ffmpeg que converte. Faixa de legenda, de
   timecode ou de metadados não toca e não atrapalha: passa. */

const (
	imagemMax    = 5 << 20   // 5 MB
	videoMax     = 16 << 20  // 16 MB: o teto histórico do vídeo no WhatsApp, o que todo aparelho aceita
	documentoMax = 100 << 20 // 100 MB
)

// Um anexo lido e conferido, pronto para subir.
type anexoSaida struct {
	tipo  string // "imagem" | "video" | "documento"
	dados []byte
	mime  string
	nome  string // documento: o nome do arquivo, que aparece na conversa

	segundos        uint32 // vídeo
	largura, altura uint32 // vídeo
}

func (a *anexoSaida) tipoMidia() whatsmeow.MediaType {
	switch a.tipo {
	case "video":
		return whatsmeow.MediaVideo
	case "documento":
		return whatsmeow.MediaDocument
	}
	return whatsmeow.MediaImage
}

func (a *anexoSaida) oQue() string {
	switch a.tipo {
	case "video":
		return "o vídeo"
	case "documento":
		return "o documento"
	}
	return "a imagem"
}

// O anexo do pedido, lido do disco; nil quando o pedido é só texto. Com
// `pasta`, o arquivo aberto tem de ser o mesmo que mora nela (dentroDaPasta).
func anexoDoPedido(p pedidoPostar, pasta string) (*anexoSaida, error) {
	switch {
	case p.Imagem != "":
		return lerAnexo("imagem", p.Imagem, pasta)
	case p.Video != "":
		return lerAnexo("video", p.Video, pasta)
	case p.Documento != "":
		return lerAnexo("documento", p.Documento, pasta)
	}
	return nil, nil
}

func lerAnexo(tipo, caminho, pasta string) (*anexoSaida, error) {
	switch tipo {
	case "imagem":
		dados, err := lerArquivo("imagem", caminho, imagemMax, pasta)
		if err != nil {
			return nil, err
		}
		if err := conferirImagem(dados); err != nil {
			return nil, err
		}
		return &anexoSaida{tipo: tipo, dados: dados, mime: http.DetectContentType(dados)}, nil
	case "video":
		dados, err := lerArquivo("vídeo", caminho, videoMax, pasta)
		if err != nil {
			return nil, err
		}
		v, err := conferirVideo(dados)
		if err != nil {
			return nil, fmt.Errorf("vídeo %s: %w", filepath.Base(caminho), err)
		}
		return &anexoSaida{tipo: tipo, dados: dados, mime: "video/mp4",
			segundos: v.segundos, largura: v.largura, altura: v.altura}, nil
	case "documento":
		dados, err := lerArquivo("documento", caminho, documentoMax, pasta)
		if err != nil {
			return nil, err
		}
		tipoMime := mime.TypeByExtension(strings.ToLower(filepath.Ext(caminho)))
		if tipoMime == "" {
			tipoMime = http.DetectContentType(dados)
		}
		return &anexoSaida{tipo: tipo, dados: dados, mime: tipoMime, nome: filepath.Base(caminho)}, nil
	}
	return nil, fmt.Errorf("anexo desconhecido: %q", tipo)
}

func lerArquivo(oQue, caminho string, teto int64, pasta string) ([]byte, error) {
	info, err := os.Stat(caminho)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", oQue, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s: %s é uma pasta", oQue, caminho)
	}
	if info.Size() > teto {
		return nil, fmt.Errorf("%s com %d bytes; o teto é %d", oQue, info.Size(), teto)
	}
	if info.Size() == 0 {
		return nil, fmt.Errorf("%s: %s está vazio", oQue, caminho)
	}
	f, err := os.Open(caminho)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", oQue, err)
	}
	defer f.Close()
	// Entre conferir o caminho e abrir, alguém com escrita na pasta pode trocar
	// o arquivo por um link para fora. Então, já aberto, o arquivo tem de ser o
	// MESMO que o caminho resolve agora, e esse tem de morar na pasta.
	if pasta != "" {
		aberto, err := f.Stat()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", oQue, err)
		}
		real, err := dentroDaPasta(pasta, caminho)
		if err != nil {
			return nil, err
		}
		agora, err := os.Stat(real)
		if err != nil || !os.SameFile(aberto, agora) {
			return nil, fmt.Errorf("%s: %s mudou enquanto era lido", oQue, caminho)
		}
	}
	// O teto vale para o que se lê, e não só para o que o Stat disse: um
	// arquivo que cresce entre os dois não passa.
	dados, err := io.ReadAll(io.LimitReader(f, teto+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", oQue, err)
	}
	if int64(len(dados)) > teto {
		return nil, fmt.Errorf("%s com mais de %d bytes; o teto é %d", oQue, teto, teto)
	}
	return dados, nil
}

// Imagem só JPEG ou PNG, com teto. É também a foto de `canal criar`.
func lerImagem(caminho string) ([]byte, error) {
	dados, err := lerArquivo("imagem", caminho, imagemMax, "")
	if err != nil {
		return nil, err
	}
	return dados, conferirImagem(dados)
}

func conferirImagem(dados []byte) error {
	if t := http.DetectContentType(dados); t != "image/jpeg" && t != "image/png" {
		return fmt.Errorf("imagem precisa ser JPEG ou PNG (veio %s)", t)
	}
	return nil
}

func mensagemDeTexto(texto string) *waE2E.Message {
	return &waE2E.Message{Conversation: proto.String(texto)}
}

// A mensagem do anexo já subido, com o texto de legenda. A chave de mídia vem
// vazia no upload de canal, que não é cifrado, e o proto a deixa de fora.
func (a *anexoSaida) mensagem(legenda string, up whatsmeow.UploadResponse) *waE2E.Message {
	var leg *string
	if legenda != "" {
		leg = proto.String(legenda)
	}
	switch a.tipo {
	case "video":
		v := &waE2E.VideoMessage{
			Mimetype: proto.String(a.mime), Caption: leg,
			URL: proto.String(up.URL), DirectPath: proto.String(up.DirectPath),
			MediaKey: up.MediaKey, FileEncSHA256: up.FileEncSHA256,
			FileSHA256: up.FileSHA256, FileLength: proto.Uint64(up.FileLength),
		}
		if a.segundos > 0 {
			v.Seconds = proto.Uint32(a.segundos)
		}
		if a.largura > 0 && a.altura > 0 {
			v.Width, v.Height = proto.Uint32(a.largura), proto.Uint32(a.altura)
		}
		return &waE2E.Message{VideoMessage: v}
	case "documento":
		return &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{
			Mimetype: proto.String(a.mime), Caption: leg,
			Title: proto.String(a.nome), FileName: proto.String(a.nome),
			URL: proto.String(up.URL), DirectPath: proto.String(up.DirectPath),
			MediaKey: up.MediaKey, FileEncSHA256: up.FileEncSHA256,
			FileSHA256: up.FileSHA256, FileLength: proto.Uint64(up.FileLength),
		}}
	}
	return &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
		Mimetype: proto.String(a.mime), Caption: leg,
		URL: proto.String(up.URL), DirectPath: proto.String(up.DirectPath),
		MediaKey: up.MediaKey, FileEncSHA256: up.FileEncSHA256,
		FileSHA256: up.FileSHA256, FileLength: proto.Uint64(up.FileLength),
	}}
}

// -- o MP4 por dentro -------------------------------------------------------

/* Um MP4 é uma árvore de caixas: 4 bytes de tamanho, 4 de tipo, o conteúdo. O
   que interessa mora em moov › trak › mdia › minf › stbl › stsd, onde cada
   faixa diz o codec pelo tipo da entrada (avc1 é H.264; mp4a é áudio MPEG-4,
   e o codec exato vem no esds). A duração está em moov › mvhd, e a largura e a
   altura no tkhd da faixa de vídeo. */

type videoVisto struct {
	segundos        uint32
	largura, altura uint32
}

const converterVideo = "converta com: ffmpeg -i entrada -map 0:v:0 -map 0:a:0? -c:v libx264 -pix_fmt yuv420p -c:a aac -movflags +faststart saida.mp4"

func conferirVideo(dados []byte) (videoVisto, error) {
	var v videoVisto
	caixas, err := lerCaixas(dados)
	if err != nil {
		return v, err
	}
	if len(caixas) == 0 || caixas[0].tipo != "ftyp" {
		return v, fmt.Errorf("não é MP4 (falta a caixa ftyp no começo); %s", converterVideo)
	}
	if ftyp := caixas[0].dados; len(ftyp) >= 4 && string(ftyp[:4]) == "qt  " {
		return v, fmt.Errorf("é MOV (QuickTime), não MP4; %s", converterVideo)
	}
	moov := achar(caixas, "moov")
	if moov == nil {
		return v, fmt.Errorf("MP4 sem a caixa moov: o arquivo está incompleto")
	}
	filhas, err := lerCaixas(moov)
	if err != nil {
		return v, err
	}
	if mvhd := achar(filhas, "mvhd"); mvhd != nil {
		v.segundos = duracao(mvhd)
	}
	temVideo := false
	for _, trak := range filhas {
		if trak.tipo != "trak" {
			continue
		}
		f := faixa(trak.dados)
		switch f.tipo {
		case "vide":
			if f.problema != "" {
				return v, fmt.Errorf("%s: não toca em todo celular, e o WhatsApp quer H.264 de 8 bits; %s", f.problema, converterVideo)
			}
			temVideo = true
			if v.largura == 0 {
				v.largura, v.altura = f.largura, f.altura
			}
		case "soun":
			if f.problema != "" {
				return v, fmt.Errorf("%s: o WhatsApp quer som AAC; %s", f.problema, converterVideo)
			}
			// legenda (text, sbtl), timecode (tmcd), metadados: não tocam, não atrapalham
		}
	}
	if !temVideo {
		return v, fmt.Errorf("não há faixa de vídeo H.264 no MP4; %s", converterVideo)
	}
	return v, nil
}

type caixa struct {
	tipo  string
	dados []byte
}

func lerCaixas(b []byte) ([]caixa, error) {
	var out []caixa
	for len(b) > 0 {
		if len(b) < 8 {
			return nil, fmt.Errorf("MP4 truncado")
		}
		tam := uint64(binary.BigEndian.Uint32(b[:4]))
		tipo := string(b[4:8])
		cab := uint64(8)
		switch tam {
		case 0: // vai até o fim do arquivo
			tam = uint64(len(b))
		case 1: // tamanho de 64 bits logo depois do tipo
			if len(b) < 16 {
				return nil, fmt.Errorf("MP4 truncado")
			}
			tam, cab = binary.BigEndian.Uint64(b[8:16]), 16
		}
		if tam < cab || tam > uint64(len(b)) {
			return nil, fmt.Errorf("MP4 com a caixa %q de tamanho impossível", tipo)
		}
		out = append(out, caixa{tipo: tipo, dados: b[cab:tam]})
		b = b[tam:]
	}
	return out, nil
}

func achar(cs []caixa, tipo string) []byte {
	for _, c := range cs {
		if c.tipo == tipo {
			return c.dados
		}
	}
	return nil
}

// Desce pelo caminho de caixas; nil quando alguma falta.
func descer(b []byte, caminho ...string) []byte {
	for _, t := range caminho {
		cs, err := lerCaixas(b)
		if err != nil {
			return nil
		}
		if b = achar(cs, t); b == nil {
			return nil
		}
	}
	return b
}

func duracao(mvhd []byte) uint32 {
	if len(mvhd) < 1 {
		return 0
	}
	var escala, dur uint64
	if mvhd[0] == 1 { // versão 1: datas e duração em 64 bits
		if len(mvhd) < 32 {
			return 0
		}
		escala, dur = uint64(binary.BigEndian.Uint32(mvhd[20:24])), binary.BigEndian.Uint64(mvhd[24:32])
	} else {
		if len(mvhd) < 20 {
			return 0
		}
		escala, dur = uint64(binary.BigEndian.Uint32(mvhd[12:16])), uint64(binary.BigEndian.Uint32(mvhd[16:20]))
	}
	// Duração toda em uns é "desconhecida"; e um vídeo de mais de um dia não é
	// vídeo de WhatsApp: em vez de transbordar, a duração fica de fora.
	if escala == 0 || dur/escala > 86400 {
		return 0
	}
	return uint32((dur + escala/2) / escala)
}

// O que uma faixa diz de si: o tipo (vide, soun, text, tmcd…, do hdlr), a
// largura e a altura do tkhd, e, nas faixas de vídeo e de som, o que impede de
// tocar ("" quando nada).
type faixaVista struct {
	tipo            string
	largura, altura uint32
	problema        string
}

func faixa(trak []byte) faixaVista {
	var f faixaVista
	if tkhd := descer(trak, "tkhd"); len(tkhd) >= 8 {
		// Os dois últimos campos do tkhd são largura e altura, em ponto fixo 16.16.
		f.largura = binary.BigEndian.Uint32(tkhd[len(tkhd)-8:]) >> 16
		f.altura = binary.BigEndian.Uint32(tkhd[len(tkhd)-4:]) >> 16
	}
	// hdlr: versão e flags (4), pre_defined (4), handler_type (4).
	if hdlr := descer(trak, "mdia", "hdlr"); len(hdlr) >= 12 {
		f.tipo = string(hdlr[8:12])
	}
	if f.tipo != "vide" && f.tipo != "soun" {
		return f
	}
	entrada, ok := primeiraEntrada(trak)
	if !ok {
		f.problema = "faixa sem a descrição do codec"
		return f
	}
	if f.tipo == "vide" {
		f.problema = problemaDoVideo(entrada)
	} else {
		f.problema = problemaDoSom(entrada)
	}
	return f
}

func primeiraEntrada(trak []byte) (caixa, bool) {
	stsd := descer(trak, "mdia", "minf", "stbl", "stsd")
	if len(stsd) < 8 {
		return caixa{}, false
	}
	entradas, err := lerCaixas(stsd[8:]) // versão e flags (4), número de entradas (4)
	if err != nil || len(entradas) == 0 {
		return caixa{}, false
	}
	return entradas[0], true
}

/* O H.264 que todo celular decodifica é o de 8 bits em 4:2:0, e o perfil diz
   isso: o byte 1 do avcC. Baseline (66), Main (77), Extended (88) e High (100)
   passam; High 10 (110), 4:2:2 (122), 4:4:4 (244) e CAVLC 4:4:4 (44) são os que
   saem de gravação de tela e de sequência de imagens sem -pix_fmt yuv420p, e
   que o celular recebe e não toca. */

func problemaDoVideo(e caixa) string {
	if e.tipo != "avc1" && e.tipo != "avc3" {
		return "o codec " + strings.TrimSpace(e.tipo)
	}
	// Entrada visual: 78 bytes fixos, depois as caixas filhas (avcC, pasp…).
	if len(e.dados) < 78 {
		return "H.264 sem a configuração do codec"
	}
	filhas, err := lerCaixas(e.dados[78:])
	if err != nil {
		return "H.264 com a configuração ilegível"
	}
	avcC := achar(filhas, "avcC")
	if len(avcC) < 2 {
		return "H.264 sem a configuração do codec"
	}
	switch perfil := avcC[1]; perfil {
	case 66, 77, 88, 100:
		return ""
	default:
		return fmt.Sprintf("H.264 no perfil %d (10 bits, 4:2:2 ou 4:4:4)", perfil)
	}
}

func problemaDoSom(e caixa) string {
	if e.tipo != "mp4a" {
		return "o som " + strings.TrimSpace(e.tipo)
	}
	if aac(e.dados) {
		return ""
	}
	return "o som não é AAC (MP3?)"
}

// A entrada mp4a tem 28 bytes fixos (mais 16 na versão 1 e 36 na versão 2 do
// QuickTime) e, depois, as caixas filhas; o esds diz o codec no
// objectTypeIndication: 0x40 é AAC (MPEG-4), 0x66 a 0x68 é AAC do MPEG-2. O
// QuickTime às vezes embrulha o esds numa caixa wave.
func aac(mp4a []byte) bool {
	if len(mp4a) < 28 {
		return false
	}
	fixo := 28
	switch binary.BigEndian.Uint16(mp4a[8:10]) {
	case 1:
		fixo += 16
	case 2:
		fixo += 36
	}
	if len(mp4a) < fixo {
		return false
	}
	filhas, err := lerCaixas(mp4a[fixo:])
	if err != nil {
		return false
	}
	esds := achar(filhas, "esds")
	if esds == nil {
		if wave := achar(filhas, "wave"); wave != nil {
			esds = descer(wave, "esds")
		}
	}
	if len(esds) < 4 {
		return false
	}
	ot, ok := tipoDoObjeto(esds[4:])
	return ok && (ot == 0x40 || ot == 0x66 || ot == 0x67 || ot == 0x68)
}

// ES_Descriptor (0x03) › DecoderConfigDescriptor (0x04) › objectTypeIndication.
func tipoDoObjeto(b []byte) (byte, bool) {
	tag, corpo, ok := descritor(b)
	if !ok || tag != 0x03 || len(corpo) < 3 {
		return 0, false
	}
	flags := corpo[2]
	corpo = corpo[3:]    // ES_ID (2) e as flags (1)
	if flags&0x80 != 0 { // dependsOn_ES_ID
		if len(corpo) < 2 {
			return 0, false
		}
		corpo = corpo[2:]
	}
	if flags&0x40 != 0 { // URL
		if len(corpo) < 1 || len(corpo) < 1+int(corpo[0]) {
			return 0, false
		}
		corpo = corpo[1+int(corpo[0]):]
	}
	if flags&0x20 != 0 { // OCR_ES_ID
		if len(corpo) < 2 {
			return 0, false
		}
		corpo = corpo[2:]
	}
	tag, corpo, ok = descritor(corpo)
	if !ok || tag != 0x04 || len(corpo) < 1 {
		return 0, false
	}
	return corpo[0], true
}

// Um descritor MPEG-4: a tag, o tamanho em até 4 bytes de 7 bits, o corpo.
func descritor(b []byte) (byte, []byte, bool) {
	if len(b) < 2 {
		return 0, nil, false
	}
	tag, n, i := b[0], 0, 1
	for ; i < len(b) && i <= 4; i++ {
		n = n<<7 | int(b[i]&0x7f)
		if b[i]&0x80 == 0 {
			i++
			break
		}
	}
	if i+n > len(b) {
		return 0, nil, false
	}
	return tag, b[i : i+n], true
}
