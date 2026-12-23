package runtime

// Snapshot devolve o retrato da chamada ao vivo sem se inscrever nela: não conta como monitor e não
// ocupa vaga. Serve a leituras repetidas (detalhe da conversa pela API compatível) e à conferência
// de comandos. Chamada de outra organização é igual a chamada inexistente.
func (h *LiveHub) Snapshot(orgID, convID string) (LiveSnapshot, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	lc := h.calls[convID]
	if lc == nil || lc.orgID != orgID {
		return LiveSnapshot{}, false
	}
	return LiveSnapshot{
		Call:      lc.snapshotMeta(),
		Events:    append([]LiveEvent(nil), lc.events...),
		Truncated: lc.truncated,
	}, true
}

// CallMeta é o Snapshot sem os eventos (barato): metadados e capabilities da chamada ao vivo.
func (h *LiveHub) CallMeta(orgID, convID string) (LiveCall, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	lc := h.calls[convID]
	if lc == nil || lc.orgID != orgID {
		return LiveCall{}, false
	}
	return lc.snapshotMeta(), true
}
