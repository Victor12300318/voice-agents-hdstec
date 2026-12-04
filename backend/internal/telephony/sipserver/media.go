package sipserver

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"voiceagent/internal/telephony/audio"
)

const (
	frameBytes = 160 // 20 ms de G.711 a 8 kHz
	// Sem áudio do PBX por esse tempo a ligação é dada como morta e encerrada.
	rtpIdleTimeout = 60 * time.Second
)

// portPool distribui portas UDP de áudio dentro da faixa publicada no servidor.
type portPool struct {
	mu       sync.Mutex
	min, max int
	next     int
}

func (p *portPool) listen() (*net.UDPConn, int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.next < p.min || p.next > p.max {
		p.next = p.min
	}
	for i := 0; i <= p.max-p.min; i++ {
		port := p.next
		p.next++
		if p.next > p.max {
			p.next = p.min
		}
		conn, err := net.ListenUDP("udp", &net.UDPAddr{Port: port})
		if err == nil {
			return conn, port, nil
		}
	}
	return nil, 0, errors.New("sem porta de áudio livre")
}

// media é o áudio RTP de uma chamada. Por dentro o áudio é μ-law; A-law é convertido na borda.
type media struct {
	conn   *net.UDPConn
	port   int
	pt     uint8
	remote atomic.Pointer[net.UDPAddr]

	in     chan []byte // quadros μ-law recebidos do PBX
	idle   chan struct{}
	done   chan struct{}
	once   sync.Once
	outMu  sync.Mutex
	out    []byte // μ-law aguardando envio
	paused atomic.Bool

	lastRecv atomic.Int64

	// Diagnóstico: pacotes de áudio recebidos e enviados, pacotes com outro payload, e de onde
	// veio o primeiro pacote.
	recv, sent, otherPT atomic.Int64
	first               chan *net.UDPAddr
}

func newMedia(conn *net.UDPConn, port int, o offer) *media {
	m := &media{
		conn: conn, port: port, pt: o.pt,
		in: make(chan []byte, 256), idle: make(chan struct{}), done: make(chan struct{}),
		first: make(chan *net.UDPAddr, 1),
	}
	m.remote.Store(o.addr)
	m.paused.Store(o.hold)
	m.lastRecv.Store(time.Now().UnixMilli())
	go m.readLoop()
	go m.writeLoop()
	return m
}

// update aplica um novo SDP do PBX no meio da chamada (espera, retomada, troca de endereço).
func (m *media) update(o offer) {
	if !o.addr.IP.IsUnspecified() {
		m.remote.Store(o.addr)
	}
	m.paused.Store(o.hold)
	m.lastRecv.Store(time.Now().UnixMilli())
}

func (m *media) readLoop() {
	buf := make([]byte, 1500)
	for {
		n, src, err := m.conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if n < 12 || buf[0]>>6 != 2 {
			continue
		}
		hdr := 12 + 4*int(buf[0]&0x0F)
		if buf[0]&0x10 != 0 { // extensão de cabeçalho
			if n < hdr+4 {
				continue
			}
			hdr += 4 + 4*int(binary.BigEndian.Uint16(buf[hdr+2:hdr+4]))
		}
		end := n
		if buf[0]&0x20 != 0 { // padding
			end -= int(buf[n-1])
		}
		if hdr >= end {
			continue
		}
		if buf[1]&0x7F != m.pt {
			m.otherPT.Add(1)
			continue // DTMF (telephone-event) e outros payloads não vão para o modelo
		}
		if m.recv.Add(1) == 1 {
			m.first <- src
		}
		// RTP simétrico: responde para de onde o áudio realmente chega (PBX atrás de NAT).
		if cur := m.remote.Load(); cur == nil || cur.Port != src.Port || !cur.IP.Equal(src.IP) {
			m.remote.Store(src)
		}
		m.lastRecv.Store(time.Now().UnixMilli())
		payload := append([]byte(nil), buf[hdr:end]...)
		if m.pt == ptPCMA {
			payload = audio.ALawToMuLaw(payload)
		}
		select {
		case m.in <- payload:
		default: // consumidor atrasado: descarta em vez de acumular atraso
		}
	}
}

// writeLoop envia um quadro a cada 20 ms. Sem fala do agente vai silêncio, para o PBX não
// derrubar a chamada por falta de áudio.
func (m *media) writeLoop() {
	var rnd [8]byte
	_, _ = rand.Read(rnd[:])
	ssrc := binary.BigEndian.Uint32(rnd[0:4])
	seq := binary.BigEndian.Uint16(rnd[4:6])
	ts := binary.BigEndian.Uint32(rnd[4:8])
	pkt := make([]byte, 12+frameBytes)
	first := true
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-m.done:
			return
		case <-ticker.C:
		}
		if !m.paused.Load() && time.Now().UnixMilli()-m.lastRecv.Load() > rtpIdleTimeout.Milliseconds() {
			select {
			case <-m.idle:
			default:
				close(m.idle)
			}
			return
		}
		frame := pkt[12:]
		m.outMu.Lock()
		n := copy(frame, m.out)
		m.out = m.out[n:]
		if len(m.out) == 0 {
			m.out = nil
		}
		m.outMu.Unlock()
		for i := n; i < frameBytes; i++ {
			frame[i] = 0xFF // silêncio em μ-law
		}
		if m.pt == ptPCMA {
			copy(frame, audio.MuLawToALaw(frame))
		}
		pkt[0] = 0x80
		pkt[1] = m.pt
		if first {
			pkt[1] |= 0x80
			first = false
		}
		binary.BigEndian.PutUint16(pkt[2:4], seq)
		binary.BigEndian.PutUint32(pkt[4:8], ts)
		binary.BigEndian.PutUint32(pkt[8:12], ssrc)
		seq++
		ts += frameBytes
		if dst := m.remote.Load(); dst != nil && dst.Port != 0 && !dst.IP.IsUnspecified() {
			if _, err := m.conn.WriteToUDP(pkt, dst); err == nil {
				m.sent.Add(1)
			}
		}
	}
}

func (m *media) enqueue(mulaw []byte) {
	m.outMu.Lock()
	m.out = append(m.out, mulaw...)
	m.outMu.Unlock()
}

// flush descarta o que ainda não foi falado (o cliente interrompeu o agente).
func (m *media) flush() {
	m.outMu.Lock()
	m.out = nil
	m.outMu.Unlock()
}

// pending é quanto áudio do agente ainda falta tocar.
func (m *media) pending() time.Duration {
	m.outMu.Lock()
	defer m.outMu.Unlock()
	return time.Duration(len(m.out)) * time.Second / 8000
}

func (m *media) close() {
	m.once.Do(func() {
		close(m.done)
		_ = m.conn.Close()
	})
}
