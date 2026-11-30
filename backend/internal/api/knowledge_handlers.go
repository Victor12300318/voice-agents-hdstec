package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"voiceagent/internal/auth"
	"voiceagent/internal/knowledge"
)

type kbPayload struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type docPayload struct {
	Name    string `json:"name"`
	Content string `json:"content"`
	// URL: importa o texto de uma página em vez de receber content.
	URL string `json:"url"`
}

func (s *Server) listKnowledgeBases(w http.ResponseWriter, r *http.Request) {
	orgID := auth.FromContext(r.Context()).OrganizationID
	list, err := s.Store.ListKnowledgeBases(r.Context(), orgID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) createKnowledgeBase(w http.ResponseWriter, r *http.Request) {
	var req kbPayload
	if !decode(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || utf8.RuneCountInString(req.Name) > 100 {
		writeError(w, http.StatusBadRequest, "nome da base de conhecimento é obrigatório (máx. 100 caracteres)")
		return
	}
	orgID := auth.FromContext(r.Context()).OrganizationID
	kb, err := s.Store.CreateKnowledgeBase(r.Context(), orgID, req.Name, req.Description)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, kb)
}

func (s *Server) getKnowledgeBase(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !isUUID(id) {
		writeError(w, http.StatusNotFound, "não encontrado")
		return
	}
	orgID := auth.FromContext(r.Context()).OrganizationID
	kb, err := s.Store.GetKnowledgeBase(r.Context(), orgID, id)
	if err != nil {
		s.notFoundOr(w, r, err)
		return
	}
	docs, err := s.Store.ListDocuments(r.Context(), orgID, id)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"knowledge_base": kb,
		"documents":      docs,
	})
}

func (s *Server) updateKnowledgeBase(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !isUUID(id) {
		writeError(w, http.StatusNotFound, "não encontrado")
		return
	}
	var req kbPayload
	if !decode(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || utf8.RuneCountInString(req.Name) > 100 {
		writeError(w, http.StatusBadRequest, "nome é obrigatório")
		return
	}
	orgID := auth.FromContext(r.Context()).OrganizationID
	updated, err := s.Store.UpdateKnowledgeBase(r.Context(), orgID, id, req.Name, req.Description)
	if err != nil {
		s.notFoundOr(w, r, err)
		return
	}
	s.reindexKnowledgeBase(orgID, id)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) deleteKnowledgeBase(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !isUUID(id) {
		writeError(w, http.StatusNotFound, "não encontrado")
		return
	}
	orgID := auth.FromContext(r.Context()).OrganizationID
	if err := s.Store.DeleteKnowledgeBase(r.Context(), orgID, id); err != nil {
		s.notFoundOr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// addDocument cria um documento a partir de texto colado (name, content), de uma página
// (url) ou de um arquivo enviado como multipart/form-data (campo "file", "name" opcional).
func (s *Server) addDocument(w http.ResponseWriter, r *http.Request) {
	kbID := r.PathValue("id")
	if !isUUID(kbID) {
		writeError(w, http.StatusNotFound, "não encontrado")
		return
	}
	var name, content, source string
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, knowledge.MaxFileBytes+(1<<20))
		file, header, err := r.FormFile("file")
		if err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("envie o arquivo no campo \"file\" (máx. %d MB)", knowledge.MaxFileBytes>>20))
			return
		}
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, knowledge.MaxFileBytes+1))
		if err != nil || len(data) > knowledge.MaxFileBytes {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("arquivo acima de %d MB", knowledge.MaxFileBytes>>20))
			return
		}
		source = path.Base(strings.ReplaceAll(header.Filename, "\\", "/"))
		name = strings.TrimSpace(r.FormValue("name"))
		if name == "" {
			name = source
		}
		if content, err = knowledge.ExtractFile(source, data); err != nil {
			writeError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
	} else {
		var req docPayload
		if !decode(w, r, &req) {
			return
		}
		name, content = strings.TrimSpace(req.Name), req.Content
		if u := strings.TrimSpace(req.URL); u != "" {
			title, text, err := s.fetchKnowledgeURL(r.Context(), u)
			if err != nil {
				writeError(w, http.StatusUnprocessableEntity, err.Error())
				return
			}
			content, source = text, u
			if name == "" {
				name = title
			}
			if name == "" {
				name = u
			}
		} else {
			content = knowledge.CleanText(content)
		}
	}
	if name == "" {
		writeError(w, http.StatusBadRequest, "nome do documento é obrigatório")
		return
	}
	if utf8.RuneCountInString(name) > 200 {
		name = string([]rune(name)[:200])
	}
	if strings.TrimSpace(content) == "" {
		writeError(w, http.StatusBadRequest, "o documento está vazio")
		return
	}
	if len(content) > knowledge.MaxDocumentChars {
		writeError(w, http.StatusUnprocessableEntity, fmt.Sprintf(
			"o texto do documento tem %d KB e o limite é %d KB por documento. Divida em partes menores.",
			len(content)/1000, knowledge.MaxDocumentChars/1000))
		return
	}
	orgID := auth.FromContext(r.Context()).OrganizationID
	doc, err := s.Store.CreateDocument(r.Context(), orgID, kbID, name, content, source)
	if err != nil {
		s.notFoundOr(w, r, err)
		return
	}
	s.reindexKnowledgeBase(orgID, kbID)
	writeJSON(w, http.StatusCreated, doc)
}

// fetchKnowledgeURL baixa uma página ou arquivo público e devolve o título e o texto.
func (s *Server) fetchKnowledgeURL(ctx context.Context, raw string) (title, text string, err error) {
	u, perr := url.Parse(raw)
	if perr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", "", errors.New("URL inválida: use um endereço http:// ou https://")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", "", errors.New("URL inválida")
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; knowledge-import)")
	req.Header.Set("Accept", "text/html,text/plain,application/pdf;q=0.9,*/*;q=0.5")
	client := s.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", "", errors.New("não foi possível abrir a URL: " + err.Error())
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return "", "", fmt.Errorf("a URL respondeu HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, knowledge.MaxFileBytes+1))
	if err != nil {
		return "", "", errors.New("falha ao ler a URL: " + err.Error())
	}
	if len(data) > knowledge.MaxFileBytes {
		return "", "", fmt.Errorf("o conteúdo da URL passa de %d MB", knowledge.MaxFileBytes>>20)
	}
	contentType := resp.Header.Get("Content-Type")
	mediaType, _, _ := mime.ParseMediaType(contentType)
	ext := strings.ToLower(path.Ext(u.Path))
	switch {
	case mediaType == "application/pdf" || ext == ".pdf":
		text, err = knowledge.ExtractFile("arquivo.pdf", data)
	case ext == ".docx" || ext == ".csv" || ext == ".md" || ext == ".txt":
		text, err = knowledge.ExtractFile("arquivo"+ext, data)
	case mediaType == "text/plain" || mediaType == "text/markdown":
		text, err = knowledge.ExtractFile("arquivo.txt", data)
	case mediaType == "" || strings.Contains(mediaType, "html"):
		if title, text, err = knowledge.ExtractHTML(data, contentType); err == nil {
			if text = knowledge.CleanText(text); text == "" {
				err = errors.New("nenhum texto encontrado na página (o conteúdo pode ser carregado por JavaScript)")
			}
		}
	default:
		err = fmt.Errorf("tipo de conteúdo não aceito: %s", mediaType)
	}
	return title, text, err
}

// searchKnowledgeBase roda na base a mesma busca que o agente faz durante a chamada, para
// conferir o que uma pergunta devolve.
func (s *Server) searchKnowledgeBase(w http.ResponseWriter, r *http.Request) {
	kbID := r.PathValue("id")
	if !isUUID(kbID) {
		writeError(w, http.StatusNotFound, "não encontrado")
		return
	}
	var req struct {
		Query string `json:"query"`
	}
	if !decode(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Query) == "" {
		writeError(w, http.StatusBadRequest, "informe a pergunta em query")
		return
	}
	orgID := auth.FromContext(r.Context()).OrganizationID
	if _, err := s.Store.GetKnowledgeBase(r.Context(), orgID, kbID); err != nil {
		s.notFoundOr(w, r, err)
		return
	}
	if s.Runtime == nil || s.Runtime.Knowledge == nil {
		writeError(w, http.StatusServiceUnavailable, "busca indisponível")
		return
	}
	ix, err := s.Runtime.Knowledge.Index(r.Context(), orgID, kbID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	// Seções curtas ficam sempre no prompt e não passam pela busca.
	inline := []string{}
	for _, sec := range ix.Sections {
		if sec.Inline {
			title := sec.Doc
			if sec.Title != "" {
				title += " — " + sec.Title
			}
			inline = append(inline, title)
		}
	}
	out := map[string]any{"searchable": ix.Searchable, "chunks": len(ix.Chunks), "sections": len(ix.Sections), "inline_sections": inline}
	if ix.Searchable {
		res := s.Runtime.Knowledge.Search(r.Context(), orgID, []string{kbID}, req.Query)
		out["text"], out["hits"], out["omitted"], out["mode"], out["elapsed_ms"] = res.Text, res.Hits, res.Omitted, res.Mode, res.ElapsedMS
	}
	writeJSON(w, http.StatusOK, out)
}

// reindexKnowledgeBase refaz, em segundo plano, o índice de busca da base alterada.
func (s *Server) reindexKnowledgeBase(orgID, kbID string) {
	if s.Runtime != nil && s.Runtime.Knowledge != nil {
		s.Runtime.Knowledge.Refresh(orgID, kbID)
	}
}

func (s *Server) deleteDocument(w http.ResponseWriter, r *http.Request) {
	kbID := r.PathValue("id")
	docID := r.PathValue("doc_id")
	if !isUUID(kbID) || !isUUID(docID) {
		writeError(w, http.StatusNotFound, "não encontrado")
		return
	}
	orgID := auth.FromContext(r.Context()).OrganizationID
	if err := s.Store.DeleteDocument(r.Context(), orgID, kbID, docID); err != nil {
		s.notFoundOr(w, r, err)
		return
	}
	s.reindexKnowledgeBase(orgID, kbID)
	w.WriteHeader(http.StatusNoContent)
}
