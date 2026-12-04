package audio

// G.711 A-law, usado por PBXs que não oferecem μ-law (padrão na Europa e comum no Brasil).
// O pipeline de áudio trabalha em μ-law; estas tabelas convertem na borda do RTP.

var (
	alawToMulaw [256]byte
	mulawToAlaw [256]byte
)

func init() {
	for i := 0; i < 256; i++ {
		alawToMulaw[i] = EncodeMuLawSample(decodeALawSample(byte(i)))
		// decodeMuLawSample direto: a tabela de DecodeMuLawSample é preenchida no init de
		// mulaw.go, que roda depois deste (ordem alfabética dos arquivos).
		mulawToAlaw[i] = encodeALawSample(decodeMuLawSample(byte(i)))
	}
}

func decodeALawSample(a byte) int16 {
	a ^= 0x55
	t := int16(a&0x0F) << 4
	seg := (a & 0x70) >> 4
	switch seg {
	case 0:
		t += 8
	case 1:
		t += 0x108
	default:
		t += 0x108
		t <<= seg - 1
	}
	if a&0x80 != 0 {
		return t
	}
	return -t
}

func encodeALawSample(pcm int16) byte {
	mask := byte(0xD5)
	v := int(pcm)
	if v < 0 {
		mask = 0x55
		v = -v - 1
	}
	if v > 32767 {
		v = 32767
	}
	seg := 0
	for limit := 0xFF; seg < 8 && v > limit; seg++ {
		limit = limit<<1 | 1
	}
	if seg >= 8 {
		return 0x7F ^ mask
	}
	var a byte
	if seg < 2 {
		a = byte(seg<<4) | byte((v>>4)&0x0F)
	} else {
		a = byte(seg<<4) | byte((v>>(seg+3))&0x0F)
	}
	return a ^ mask
}

// ALawToMuLaw converte um quadro A-law em μ-law, amostra a amostra.
func ALawToMuLaw(in []byte) []byte {
	out := make([]byte, len(in))
	for i, b := range in {
		out[i] = alawToMulaw[b]
	}
	return out
}

// MuLawToALaw converte um quadro μ-law em A-law, amostra a amostra.
func MuLawToALaw(in []byte) []byte {
	out := make([]byte, len(in))
	for i, b := range in {
		out[i] = mulawToAlaw[b]
	}
	return out
}
