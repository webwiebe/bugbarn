package api

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strings"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

const (
	maxAPIKeyNameLength = 80
	keyHintChars        = 4
)

// createdKey is the one response that carries a key's value. The server stores
// only the hash, so the value cannot be shown again.
type createdKey struct {
	safeKey
	Key string `json:"key"`
}

// createAPIKey makes a key for a project, the same as `bugbarn apikey create`.
// The value is returned once and never logged.
func (s *Server) createAPIKey(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name    string `json:"name"`
		Project string `json:"project"`
		Scope   string `json:"scope"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		http.Error(w, `invalid JSON body: want {"name": "...", "project": "slug", "scope": "full|ingest|read"}`, http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || len(name) > maxAPIKeyNameLength {
		http.Error(w, "name is required and at most 80 characters", http.StatusBadRequest)
		return
	}
	scope := body.Scope
	if scope == "" {
		scope = domain.APIKeyScopeFull
	}
	switch scope {
	case domain.APIKeyScopeFull, domain.APIKeyScopeIngest, domain.APIKeyScopeRead:
	default:
		http.Error(w, "scope must be full, ingest or read", http.StatusBadRequest)
		return
	}
	project, err := s.projects.BySlug(r.Context(), strings.TrimSpace(body.Project))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		http.Error(w, "could not generate a key", http.StatusInternalServerError)
		return
	}
	plaintext := hex.EncodeToString(raw[:])
	key, err := s.projects.CreateAPIKey(r.Context(), name, project.ID, hex.EncodeToString(sha256Sum(plaintext)), scope)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	hint := plaintext[:keyHintChars] + "…" + plaintext[len(plaintext)-keyHintChars:]
	if err := s.projects.SetAPIKeyHint(r.Context(), key.ID, hint); err != nil {
		hint = ""
	}
	writeJSONStatus(w, http.StatusCreated, createdKey{
		safeKey: safeKey{ID: key.ID, Name: key.Name, ProjectID: key.ProjectID, Scope: key.Scope, CreatedAt: key.CreatedAt, Hint: hint},
		Key:     plaintext,
	})
}
