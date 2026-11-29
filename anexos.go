package main

import (
	"encoding/binary"
	"fmt"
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
   vídeo H.264 e, se houver som, AAC. Então a ponte abre as caixas do MP4 (só a
   biblioteca padrão: são caixas de tamanho e tipo) e confere os codecs. HEVC,
   VP9, MOV do iPhone e MP3 dentro de MP4 são recusados com o comando do ffmpeg
   que converte. */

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

// O anexo do pedido, lido do disco; nil quando o pedido é só texto.
func anexoDoPedido(p pedidoPostar) (*anexoSaida, error) {
	switch {
	case p.Imagem != "":
		return lerAnexo("imagem", p.Imagem)
	case p.Video != "":
		return lerAnexo("video", p.Video)
	case p.Documento != "":
		return lerAnexo("documento", p.Documento)
	}
	return nil, nil
}

func lerAnexo(tipo, caminho string) (*anexoSaida, error) {
	switch tipo {
	case "imagem":
		dados, err := lerImagem(caminho)
		if err != nil {
			return nil, err
		}
		return &anexoSaida{tipo: tipo, dados: dados, mime: http.DetectContentType(dados)}, nil
	case "video":
		dados, err := lerArquivo("vídeo", caminho, videoMax)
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
		dados, err := lerArquivo("documento", caminho, documentoMax)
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

func lerArquivo(oQue, caminho string, teto int64) ([]byte, error) {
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
	return os.ReadFile(caminho)
}

// Imagem só JPEG ou PNG, com teto. É também a foto de `canal criar`.
func lerImagem(caminho string) ([]byte, error) {
	dados, err := lerArquivo("imagem", caminho, imagemMax)
	if err != nil {
		return nil, err
	}
	if t := http.DetectContentType(dados); t != "image/jpeg" && t != "image/png" {
		return nil, fmt.Errorf("imagem precisa ser JPEG ou PNG (veio %s)", t)
	}
	return dados, nil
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

const converterVideo = "converta com: ffmpeg -i entrada -c:v libx264 -pix_fmt yuv420p -c:a aac -movflags +faststart saida.mp4"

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
		codec, l, a, err := faixa(trak.dados)
		if err != nil {
			return v, err
		}
		switch codec {
		case "avc1", "avc3":
			temVideo = true
			if v.largura == 0 {
				v.largura, v.altura = l, a
			}
		case "aac":
		case "":
			// faixa sem amostra que se conheça (texto, metadados): não toca, não atrapalha
		default:
			return v, fmt.Errorf("o codec %s não toca em todo celular: o WhatsApp quer vídeo H.264 e som AAC; %s",
				codec, converterVideo)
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
	if escala == 0 {
		return 0
	}
	return uint32((dur + escala/2) / escala)
}

// O codec da faixa ("avc1", "aac", o tipo cru da entrada, ou "" quando não há
// entrada), e a largura e a altura do tkhd.
func faixa(trak []byte) (codec string, largura, altura uint32, err error) {
	if tkhd := descer(trak, "tkhd"); len(tkhd) >= 8 {
		// Os dois últimos campos do tkhd são largura e altura, em ponto fixo 16.16.
		largura = binary.BigEndian.Uint32(tkhd[len(tkhd)-8:]) >> 16
		altura = binary.BigEndian.Uint32(tkhd[len(tkhd)-4:]) >> 16
	}
	stsd := descer(trak, "mdia", "minf", "stbl", "stsd")
	if len(stsd) < 8 {
		return "", largura, altura, nil
	}
	entradas, err := lerCaixas(stsd[8:]) // versão e flags (4), número de entradas (4)
	if err != nil || len(entradas) == 0 {
		return "", largura, altura, err
	}
	e := entradas[0]
	if e.tipo != "mp4a" {
		return strings.TrimSpace(e.tipo), largura, altura, nil
	}
	if aac(e.dados) {
		return "aac", largura, altura, nil
	}
	return "de áudio que não é AAC (MP3?)", largura, altura, nil
}

// A entrada mp4a tem 28 bytes fixos e, depois, as caixas filhas; o esds diz o
// codec no objectTypeIndication: 0x40 é AAC (MPEG-4), 0x66 a 0x68 é AAC do
// MPEG-2. O QuickTime às vezes embrulha o esds numa caixa wave.
func aac(mp4a []byte) bool {
	if len(mp4a) < 28 {
		return false
	}
	filhas, err := lerCaixas(mp4a[28:])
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
