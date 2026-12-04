package audio

import "testing"

// A conversão entre μ-law e A-law preserva o sinal nos dois sentidos. Pega o defeito em que a
// tabela μ-law→A-law era montada antes da tabela μ-law e convertia tudo em silêncio.
func TestMuLawALawRoundTrip(t *testing.T) {
	for _, pcm := range []int16{-20000, -3000, -200, 200, 3000, 20000} {
		mu := EncodeMuLawSample(pcm)
		a := MuLawToALaw([]byte{mu})[0]
		got := decodeALawSample(a)
		diff := int(got) - int(pcm)
		if diff < 0 {
			diff = -diff
		}
		tol := int(pcm) / 8
		if tol < 0 {
			tol = -tol
		}
		if diff > tol+32 {
			t.Errorf("pcm %d: μ-law %#x → A-law %#x → %d", pcm, mu, a, got)
		}
		back := DecodeMuLawSample(ALawToMuLaw([]byte{a})[0])
		if (back < 0) != (pcm < 0) {
			t.Errorf("pcm %d voltou com sinal trocado: %d", pcm, back)
		}
	}
	if a := MuLawToALaw([]byte{0xFF})[0]; a != 0xD5 {
		t.Errorf("silêncio μ-law virou %#x em A-law", a)
	}
}
