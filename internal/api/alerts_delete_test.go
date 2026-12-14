package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

func TestDeleteAlertAnswers404ForAnAlertItDidNotDelete(t *testing.T) {
	t.Parallel()
	store := mustOpenStore(t)
	defer store.Close()
	server := NewServer(nil, store, nil)

	create := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/alerts", bytes.NewBufferString(`{"name":"gone","enabled":true,"condition":"new_issue"}`))
	req.Header.Set("Content-Type", "application/json")
	server.ServeHTTP(create, req)
	if create.Code != http.StatusOK {
		t.Fatalf("create alert status = %d body=%q", create.Code, create.Body.String())
	}
	var created struct {
		Alert domain.Alert `json:"alert"`
	}
	decodeResponse(t, create, &created)

	del := func(id string) int {
		rr := httptest.NewRecorder()
		server.ServeHTTP(rr, httptest.NewRequest(http.MethodDelete, "/api/v1/alerts/"+id, nil))
		return rr.Code
	}
	if got := del(created.Alert.ID); got != http.StatusOK {
		t.Fatalf("first delete status = %d, want 200", got)
	}
	if got := del(created.Alert.ID); got != http.StatusNotFound {
		t.Fatalf("second delete status = %d, want 404", got)
	}
	if got := del("alert-999999"); got != http.StatusNotFound {
		t.Fatalf("delete of an unknown alert status = %d, want 404", got)
	}
}
