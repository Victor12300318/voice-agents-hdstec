package sipserver

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
)

const (
	ptPCMU = 0
	ptPCMA = 8
)

var errNoCodec = errors.New("oferta sem áudio G.711 (PCMU/PCMA) em RTP simples")

// offer é o que interessa do SDP enviado pelo PBX.
type offer struct {
	addr   *net.UDPAddr // para onde enviar o áudio
	pt     uint8        // codec escolhido: PCMU ou PCMA
	dtmfPT int          // payload de telephone-event/8000, ou -1
	hold   bool         // PBX colocou a chamada em espera (sendonly/inactive)
}

// parseOffer lê a oferta do PBX. prefer é o codec já em uso na chamada (ou -1): numa
// renegociação ele é mantido sempre que o PBX ainda o oferece.
func parseOffer(body []byte, prefer int) (offer, error) {
	o := offer{dtmfPT: -1}
	var sessionIP, mediaIP string
	var port int
	var pts []int
	inAudio, sawAudio := false, false
	for _, line := range strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if len(line) < 2 || line[1] != '=' {
			continue
		}
		val := line[2:]
		switch line[0] {
		case 'c':
			f := strings.Fields(val) // IN IP4 1.2.3.4
			if len(f) == 3 {
				ip := strings.Split(f[2], "/")[0]
				if !sawAudio {
					sessionIP = ip
				} else if inAudio {
					mediaIP = ip
				}
			}
		case 'm':
			f := strings.Fields(val) // audio 4000 RTP/AVP 0 8 101
			inAudio = false
			if len(f) >= 4 && f[0] == "audio" && !sawAudio {
				if f[2] != "RTP/AVP" {
					return o, errNoCodec
				}
				sawAudio, inAudio = true, true
				port, _ = strconv.Atoi(strings.Split(f[1], "/")[0])
				for _, p := range f[3:] {
					if n, err := strconv.Atoi(p); err == nil {
						pts = append(pts, n)
					}
				}
			}
		case 'a':
			if sawAudio && !inAudio {
				continue
			}
			switch {
			case val == "sendonly" || val == "inactive":
				o.hold = true
			case strings.HasPrefix(val, "rtpmap:"):
				f := strings.Fields(strings.TrimPrefix(val, "rtpmap:"))
				if len(f) == 2 && strings.EqualFold(f[1], "telephone-event/8000") {
					if n, err := strconv.Atoi(f[0]); err == nil {
						o.dtmfPT = n
					}
				}
			}
		}
	}
	if !sawAudio || port == 0 {
		return o, errNoCodec
	}
	chosen := -1
	for _, p := range pts {
		if p == prefer {
			chosen = p
			break
		}
		if chosen < 0 && (p == ptPCMU || p == ptPCMA) {
			chosen = p
		}
	}
	if chosen < 0 {
		return o, errNoCodec
	}
	o.pt = uint8(chosen)
	ipStr := mediaIP
	if ipStr == "" {
		ipStr = sessionIP
	}
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return o, fmt.Errorf("endereço de mídia inválido no SDP: %q", ipStr)
	}
	if ip.IsUnspecified() {
		o.hold = true
	}
	o.addr = &net.UDPAddr{IP: ip, Port: port}
	return o, nil
}

func buildAnswer(publicIP string, port int, sessID int64, o offer) []byte {
	var sb strings.Builder
	fmts := strconv.Itoa(int(o.pt))
	if o.dtmfPT >= 0 {
		fmts += " " + strconv.Itoa(o.dtmfPT)
	}
	fam := "IP4"
	if ip := net.ParseIP(publicIP); ip != nil && ip.To4() == nil {
		fam = "IP6"
	}
	fmt.Fprintf(&sb, "v=0\r\no=- %d %d IN %s %s\r\ns=Inexx Agents\r\nc=IN %s %s\r\nt=0 0\r\n", sessID, sessID, fam, publicIP, fam, publicIP)
	fmt.Fprintf(&sb, "m=audio %d RTP/AVP %s\r\n", port, fmts)
	if o.pt == ptPCMA {
		sb.WriteString("a=rtpmap:8 PCMA/8000\r\n")
	} else {
		sb.WriteString("a=rtpmap:0 PCMU/8000\r\n")
	}
	if o.dtmfPT >= 0 {
		fmt.Fprintf(&sb, "a=rtpmap:%d telephone-event/8000\r\na=fmtp:%d 0-16\r\n", o.dtmfPT, o.dtmfPT)
	}
	sb.WriteString("a=ptime:20\r\n")
	if o.hold {
		sb.WriteString("a=recvonly\r\n")
	} else {
		sb.WriteString("a=sendrecv\r\n")
	}
	return []byte(sb.String())
}

// sdpSummary resume o que o PBX ofereceu (linhas de endereço e de mídia), para o diagnóstico.
func sdpSummary(body []byte) string {
	if len(body) == 0 {
		return "INVITE sem SDP"
	}
	var keep []string
	for _, line := range strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "m=") || strings.HasPrefix(line, "c=") {
			keep = append(keep, line)
		}
	}
	return strings.Join(keep, " | ")
}

func codecName(pt uint8) string {
	if pt == ptPCMA {
		return "PCMA"
	}
	return "PCMU"
}
