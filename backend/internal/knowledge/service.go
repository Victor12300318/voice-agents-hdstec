package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"strings"
	"sync"
	"time"

	"voiceagent/internal/store"
)

// ToolName é a ferramenta pela qual o modelo consulta as bases durante a chamada.
const ToolName = "consultar_base_conhecimento"

// Source é o que o serviço precisa do banco.
type Source interface {
	GetKnowledgeBase(ctx context.Context, orgID, id string) (store.KnowledgeBase, error)
	ListDocuments(ctx context.Context, orgID, kbID string) ([]store.KnowledgeDocument, error)
	ListKnowledgeBaseRefs(ctx context.Context) ([]store.KnowledgeBaseRef, error)
}

// Embedder gera os vetores dos trechos (query=false) e da pergunta (query=true).
type Embedder interface {
	Embed(ctx context.Context, texts []string, query bool) ([][]float32, error)
}

const (
	// Tempo em que um índice é reutilizado sem conferir o banco de novo.
	revalidateAfter = 60 * time.Second
	// A pergunta é feita no meio de uma chamada de voz: se o embedding demorar, a busca
	// segue só por palavras.
	queryEmbedTimeout = 1200 * time.Millisecond
	embedRetryAfter   = 5 * time.Minute
)

type cacheEntry struct {
	ix          *Index
	checkedAt   time.Time
	embedding   bool
	lastAttempt time.Time
}

// Service mantém em memória o índice de cada Knowledge Base. Os trechos vêm do texto guardado
// no banco, então a busca por palavras funciona assim que o serviço sobe; os embeddings são
// calculados em segundo plano e refeitos quando o conteúdo da base muda.
type Service struct {
	Source   Source
	Embedder Embedder // opcional: sem ele a busca é só por palavras
	Log      *slog.Logger

	mu    sync.Mutex
	cache map[string]*cacheEntry
}

func buildIndex(kb store.KnowledgeBase, docs []store.KnowledgeDocument) *Index {
	h := sha256.New()
	ix := &Index{KBID: kb.ID, Name: kb.Name}
	for _, d := range docs {
		h.Write([]byte(d.ID + "\x00" + d.Name + "\x00" + d.Content + "\x00"))
		ix.Sections = append(ix.Sections, splitSections(d.Name, d.Content)...)
	}
	ix.Hash = hex.EncodeToString(h.Sum(nil))
	ix.Searchable = markInline(ix.Sections)
	if !ix.Searchable {
		return ix
	}
	for si, s := range ix.Sections {
		if s.Inline {
			continue
		}
		ix.Chunks = append(ix.Chunks, chunkSection(si, s.Body, s.Lead != "")...)
	}
	for i := range ix.Chunks {
		ix.Chunks[i].tokens = tokenize(ix.Chunks[i].Text)
	}
	return ix
}

func (s *Service) logger() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

// Index devolve o índice atual da base, reconstruindo-o se o conteúdo mudou.
func (s *Service) Index(ctx context.Context, orgID, kbID string) (*Index, error) {
	s.mu.Lock()
	if s.cache == nil {
		s.cache = map[string]*cacheEntry{}
	}
	entry := s.cache[kbID]
	if entry != nil && time.Since(entry.checkedAt) < revalidateAfter {
		ix := entry.ix
		s.mu.Unlock()
		return ix, nil
	}
	s.mu.Unlock()

	kb, err := s.Source.GetKnowledgeBase(ctx, orgID, kbID)
	if err != nil {
		return nil, err
	}
	docs, err := s.Source.ListDocuments(ctx, orgID, kbID)
	if err != nil {
		return nil, err
	}
	fresh := buildIndex(kb, docs)

	s.mu.Lock()
	entry = s.cache[kbID]
	if entry != nil && entry.ix.Hash == fresh.Hash {
		entry.ix.Name = fresh.Name
		entry.checkedAt = time.Now()
	} else {
		entry = &cacheEntry{ix: fresh, checkedAt: time.Now()}
		s.cache[kbID] = entry
	}
	ix := entry.ix
	needEmbed := s.Embedder != nil && ix.Searchable && !ix.vectorsReady && !entry.embedding &&
		time.Since(entry.lastAttempt) > embedRetryAfter
	if needEmbed {
		entry.embedding = true
		entry.lastAttempt = time.Now()
	}
	s.mu.Unlock()

	if needEmbed {
		go s.embedIndex(kbID, ix)
	}
	return ix, nil
}

func (s *Service) embedIndex(kbID string, ix *Index) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	texts := make([]string, len(ix.Chunks))
	for i, c := range ix.Chunks {
		texts[i] = c.Text
	}
	started := time.Now()
	vecs, err := s.Embedder.Embed(ctx, texts, false)

	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.cache[kbID]; entry != nil && entry.ix == ix {
		entry.embedding = false
	}
	if err != nil || len(vecs) != len(ix.Chunks) {
		s.logger().Warn("knowledge: embeddings indisponíveis, busca segue por palavras", "kb", ix.Name, "err", err)
		return
	}
	for i := range ix.Chunks {
		ix.Chunks[i].vec = vecs[i]
	}
	ix.vectorsReady = true
	s.logger().Info("knowledge: base indexada", "kb", ix.Name, "chunks", len(ix.Chunks), "ms", time.Since(started).Milliseconds())
}

// Invalidate força a releitura da base na próxima consulta (documento adicionado ou removido).
func (s *Service) Invalidate(kbID string) {
	s.mu.Lock()
	if entry := s.cache[kbID]; entry != nil {
		entry.checkedAt = time.Time{}
	}
	s.mu.Unlock()
}

// Refresh reindexa uma base em segundo plano, fora de qualquer chamada.
func (s *Service) Refresh(orgID, kbID string) {
	s.Invalidate(kbID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := s.Index(ctx, orgID, kbID); err != nil {
			s.logger().Warn("knowledge: falha ao reindexar", "kb", kbID, "err", err)
		}
	}()
}

// WarmAll indexa todas as bases ao subir o servidor.
func (s *Service) WarmAll(ctx context.Context) {
	refs, err := s.Source.ListKnowledgeBaseRefs(ctx)
	if err != nil {
		s.logger().Warn("knowledge: falha ao listar bases", "err", err)
		return
	}
	for _, r := range refs {
		if _, err := s.Index(ctx, r.OrganizationID, r.ID); err != nil {
			s.logger().Warn("knowledge: falha ao indexar", "kb", r.ID, "err", err)
		}
	}
}

// Pointer devolve o texto que substitui a base no prompt. ok é false quando a base deve
// continuar inteira no prompt (pequena, vazia ou ilegível).
func (s *Service) Pointer(ctx context.Context, orgID, kbID string) (string, bool) {
	ix, err := s.Index(ctx, orgID, kbID)
	if err != nil || !ix.Searchable || len(ix.Chunks) == 0 {
		return "", false
	}
	return ix.PointerText(ToolName), true
}

// Search procura a pergunta nas bases indicadas e devolve os trechos relevantes.
func (s *Service) Search(ctx context.Context, orgID string, kbIDs []string, query string) Result {
	started := time.Now()
	res := Result{Mode: "palavras"}
	query = strings.TrimSpace(query)
	if query == "" {
		res.Text = "Informe em \"pergunta\" o termo a procurar."
		return res
	}
	var indexes []*Index
	wantVec := false
	for _, id := range kbIDs {
		ix, err := s.Index(ctx, orgID, id)
		if err != nil || !ix.Searchable {
			continue
		}
		indexes = append(indexes, ix)
		s.mu.Lock()
		wantVec = wantVec || ix.vectorsReady
		s.mu.Unlock()
	}
	var queryVec []float32
	if wantVec && s.Embedder != nil {
		ectx, cancel := context.WithTimeout(ctx, queryEmbedTimeout)
		vecs, err := s.Embedder.Embed(ectx, []string{query}, true)
		cancel()
		if err == nil && len(vecs) == 1 {
			queryVec = vecs[0]
			res.Mode = "híbrida"
		}
	}

	var parts []string
	budget := maxResultChars
	for _, ix := range indexes {
		s.mu.Lock()
		hits := ix.rank(query, queryVec)
		s.mu.Unlock()
		if len(hits) == 0 {
			continue
		}
		text, shown, omitted := ix.render(hits, max(budget, 600))
		budget -= len(text)
		res.Hits += shown
		res.Omitted += omitted
		res.Bases = append(res.Bases, ix.Name)
		parts = append(parts, text)
	}
	res.ElapsedMS = time.Since(started).Milliseconds()
	if len(parts) == 0 {
		res.Text = "Nenhum trecho encontrado para \"" + query + "\". Tente outro termo: um sinônimo ou o nome oficial."
		return res
	}
	res.Text = strings.Join(parts, "\n\n")
	if res.Omitted > 0 {
		res.Text += "\n\n[Há mais trechos relacionados que não couberam. Se o que procura não está acima, refine a pergunta.]"
	}
	return res
}
