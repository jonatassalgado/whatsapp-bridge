package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.mau.fi/whatsmeow"
)

// -- um MP4 de mentira, caixa por caixa ---------------------------------------

func caixaMP4(tipo string, conteudo ...[]byte) []byte {
	corpo := bytes.Join(conteudo, nil)
	b := make([]byte, 8, 8+len(corpo))
	binary.BigEndian.PutUint32(b, uint32(8+len(corpo)))
	copy(b[4:], tipo)
	return append(b, corpo...)
}

func u32(n uint32) []byte { b := make([]byte, 4); binary.BigEndian.PutUint32(b, n); return b }

func mvhd(escala, duracao uint32) []byte {
	return caixaMP4("mvhd", []byte{0, 0, 0, 0}, u32(0), u32(0), u32(escala), u32(duracao), make([]byte, 80))
}

func tkhd(largura, altura uint32) []byte {
	return caixaMP4("tkhd", make([]byte, 76), u32(largura<<16), u32(altura<<16))
}

func faixaMP4(l, a uint32, handler string, entrada []byte) []byte {
	hdlr := caixaMP4("hdlr", make([]byte, 8), []byte(handler), make([]byte, 13))
	stsd := caixaMP4("stsd", []byte{0, 0, 0, 0}, u32(1), entrada)
	return caixaMP4("trak", tkhd(l, a), caixaMP4("mdia", hdlr, caixaMP4("minf", caixaMP4("stbl", stsd))))
}

func avc1(perfil byte) []byte {
	return caixaMP4("avc1", make([]byte, 78), caixaMP4("avcC", []byte{1, perfil, 0, 30, 0xff}))
}

// Uma entrada mp4a com o esds dizendo o objectTypeIndication.
func mp4a(tipoObjeto byte) []byte {
	dec := append([]byte{0x04, 13, tipoObjeto}, make([]byte, 12)...)
	es := append([]byte{0x03, byte(3 + len(dec)), 0, 1, 0}, dec...)
	return caixaMP4("mp4a", make([]byte, 28), caixaMP4("esds", []byte{0, 0, 0, 0}, es))
}

func mp4(marca string, faixas ...[]byte) []byte {
	moov := caixaMP4("moov", append([][]byte{mvhd(1000, 12400)}, faixas...)...)
	return bytes.Join([][]byte{
		caixaMP4("ftyp", []byte(marca), u32(0x200), []byte("isomavc1")),
		caixaMP4("mdat", make([]byte, 64)),
		moov,
	}, nil)
}

var (
	videoH264 = faixaMP4(1080, 1920, "vide", avc1(100))
	somAAC    = faixaMP4(0, 0, "soun", mp4a(0x40))
)

// Guarda: os vídeos de verdade, feitos pelo ffmpeg (testdata/video), cada um
// pelo que ele é. Os que passam tocam em todo celular; os outros, não.
func TestConferirVideoDoFfmpeg(t *testing.T) {
	casos := map[string]string{ // arquivo -> trecho da recusa ("" passa)
		"ok.mp4":       "",
		"sem-som.mp4":  "",
		"timecode.mp4": "", // faixa de timecode não toca e não atrapalha
		"legenda.mp4":  "", // nem a de legenda
		"hevc.mp4":     "hvc1",
		"mp3.mp4":      "AAC",
		"yuv444.mp4":   "perfil 244",
		"dez-bits.mp4": "perfil 110",
		"iphone.mov":   "MOV",
	}
	for nome, recusa := range casos {
		dados, err := os.ReadFile(filepath.Join("testdata", "video", nome))
		if err != nil {
			t.Fatal(err)
		}
		v, err := conferirVideo(dados)
		switch {
		case recusa == "" && err != nil:
			t.Errorf("%s: recusado: %v", nome, err)
		case recusa == "" && (v.largura != 64 || v.altura != 64 || v.segundos != 1):
			t.Errorf("%s: lido %+v, esperava 64×64 e 1 s", nome, v)
		case recusa != "" && err == nil:
			t.Errorf("%s: passou, e não toca em todo celular", nome)
		case recusa != "" && (!strings.Contains(err.Error(), recusa) || !strings.Contains(err.Error(), "ffmpeg")):
			t.Errorf("%s: a recusa devia dizer %q e como converter: %v", nome, recusa, err)
		}
	}
}

// Guarda: o que não é MP4, ou mente o tamanho das caixas, é recusado sem pânico.
func TestConferirVideoMalFormado(t *testing.T) {
	if v, err := conferirVideo(mp4("isom", videoH264, somAAC)); err != nil || v.segundos != 12 || v.largura != 1080 {
		t.Fatalf("o MP4 montado à mão: %+v %v", v, err)
	}
	casos := map[string][]byte{
		"sem vídeo":         mp4("isom", somAAC),
		"vídeo sem avcC":    mp4("isom", faixaMP4(64, 64, "vide", caixaMP4("avc1", make([]byte, 78)))),
		"não é MP4":         []byte("GIF89a isto não é vídeo nenhum"),
		"caixa mentirosa":   append(caixaMP4("ftyp", []byte("isom")), 0xff, 0xff, 0xff, 0xff, 'm', 'o', 'o', 'v'),
		"truncado":          mp4("isom", videoH264)[:40],
		"esds sem corpo":    mp4("isom", videoH264, faixaMP4(0, 0, "soun", caixaMP4("mp4a", make([]byte, 28), caixaMP4("esds")))),
		"stsd sem entradas": mp4("isom", faixaMP4(64, 64, "vide", nil)),
	}
	for nome, dados := range casos {
		if _, err := conferirVideo(dados); err == nil {
			t.Errorf("%s: passou como vídeo", nome)
		}
	}
}

// Guarda: um leitor só para os anexos dos dois modos, e cada um com o seu teto.
func TestLerAnexo(t *testing.T) {
	dir := t.TempDir()
	escreve := func(nome string, dados []byte) string {
		c := filepath.Join(dir, nome)
		os.WriteFile(c, dados, 0o600)
		return c
	}
	png := escreve("a.png", []byte("\x89PNG\r\n\x1a\n0000"))
	video := escreve("v.mp4", mp4("isom", videoH264, somAAC))
	pdf := escreve("cardapio.pdf", []byte("%PDF-1.4 ..."))

	if a, err := lerAnexo("imagem", png, ""); err != nil || a.tipoMidia() != whatsmeow.MediaImage {
		t.Fatalf("imagem: %+v %v", a, err)
	}
	if a, err := lerAnexo("video", video, ""); err != nil || a.mime != "video/mp4" || a.tipoMidia() != whatsmeow.MediaVideo {
		t.Fatalf("vídeo: %+v %v", a, err)
	}
	a, err := lerAnexo("documento", pdf, "")
	if err != nil || a.nome != "cardapio.pdf" || a.mime != "application/pdf" {
		t.Fatalf("documento: %+v %v", a, err)
	}
	if _, err := lerAnexo("video", png, ""); err == nil {
		t.Error("PNG passou como vídeo")
	}
	if _, err := lerAnexo("imagem", escreve("vazio.jpg", nil), ""); err == nil {
		t.Error("arquivo vazio passou")
	}
	if _, err := lerAnexo("documento", dir, ""); err == nil {
		t.Error("pasta passou como documento")
	}
}

// Guarda: um anexo por mensagem, e documento só onde o WhatsApp mostra.
func TestConferirPedido(t *testing.T) {
	if err := conferirPedido(pedidoPostar{}, &regrasDestino); err == nil {
		t.Error("pedido vazio passou")
	}
	if err := conferirPedido(pedidoPostar{Imagem: "/a.jpg", Video: "/b.mp4"}, &regrasDestino); err == nil {
		t.Error("dois anexos numa mensagem passaram")
	}
	if err := conferirPedido(pedidoPostar{Documento: "/a.pdf"}, &regrasCanal); err == nil {
		t.Error("documento passou no modo canal")
	}
	if err := conferirPedido(pedidoPostar{Documento: "/a.pdf", Texto: "o cardápio"}, &regrasDestino); err != nil {
		t.Errorf("documento com legenda no modo destino: %v", err)
	}
	if err := conferirPedido(pedidoPostar{Video: "/a.mp4"}, &regrasCanal); err != nil {
		t.Errorf("vídeo no modo canal: %v", err)
	}
}
