package serve

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jaykv/sluice/internal/testkit"
)

func TestDemoServeLifecycle(t *testing.T) {
	srv := New(nil, true)
	h := srv.Handler()

	// GET /api/state
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/state", nil))
	testkit.Same(t, "status", rec.Code, http.StatusOK)
	var st State
	testkit.Must(t, json.Unmarshal(rec.Body.Bytes(), &st))
	testkit.Same(t, "demo", st.Demo, true)
	testkit.Same(t, "pending decisions", len(st.Decisions), 2)

	// Resolve a decision
	body := bytes.NewBufferString(`{"choice":1,"because":"faster cold start"}`)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/decisions/project-memory-layout/resolve", body))
	testkit.Same(t, "resolve status", rec.Code, http.StatusOK)

	// Create and promote an idea
	body = bytes.NewBufferString(`{"title":"Ship native UI","project":"feature","notes":"Build sluice-ui"}`)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/ideas", body))
	testkit.Same(t, "create idea", rec.Code, http.StatusCreated)
	var created struct{ ID string }
	testkit.Must(t, json.Unmarshal(rec.Body.Bytes(), &created))

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/ideas/"+created.ID+"/stage",
		bytes.NewBufferString(`{"stage":"ready","done_when":["builds clean"]}`)))
	testkit.Same(t, "stage idea", rec.Code, http.StatusOK)

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/ideas/"+created.ID+"/promote", nil))
	testkit.Same(t, "promote idea", rec.Code, http.StatusOK)

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/queue/cycle", nil))
	testkit.Same(t, "queue cycle", rec.Code, http.StatusOK)

	// Verify state updated
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/state", nil))
	testkit.Must(t, json.Unmarshal(rec.Body.Bytes(), &st))
	testkit.Same(t, "remaining decisions", len(st.Decisions), 1)
}
