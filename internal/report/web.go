package report

import (
	"bytes"
	"errors"
	"html/template"
	"net/http"

	"github.com/tweety53/flow-eval/internal/cases"
	"github.com/tweety53/flow-eval/internal/store"
)

// NewHandler returns an HTTP handler serving the Generic and Prod summaries and history pages, case and run
// detail pages, the side-by-side diff view, and JSON API endpoints. casesRoot is read on every page
// request, so a case added while serving shows up at once.
func NewHandler(st *store.Store, casesRoot string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", summaryHandler(st, casesRoot, cases.KindGeneric))
	mux.HandleFunc("GET /prod/summary", summaryHandler(st, casesRoot, cases.KindProd))
	mux.HandleFunc("GET /history", historyHandler(st, casesRoot, cases.KindGeneric))
	mux.HandleFunc("GET /prod", historyHandler(st, casesRoot, cases.KindProd))

	mux.HandleFunc("GET /cases", firstCaseHandler(st, casesRoot))
	mux.HandleFunc("GET /cases/{kind}/{suite}/{id}", caseHandler(st, casesRoot))
	mux.HandleFunc("GET /cases/{kind}/{suite}/{id}/runs/{launch}", caseRunHandler(st, casesRoot))
	for _, name := range []string{"mockup.png", "capture.png"} {
		mux.HandleFunc("GET /cases/{kind}/{suite}/{id}/"+name, caseImageHandler(casesRoot, name))
	}

	mux.HandleFunc("GET /runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		detail, err := st.GetRun(r.Context(), id)
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		renderHTML(w, runTmpl, newRunPage(detail, casesRoot))
	})

	mux.HandleFunc("GET /diff", diffHandler(st))

	mux.HandleFunc("GET /api/runs", func(w http.ResponseWriter, r *http.Request) {
		runs, err := st.ListRuns(r.Context(), store.RunFilter{
			Kind: r.URL.Query().Get("kind"), Role: r.URL.Query().Get("role"), Limit: 200,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = WriteJSON(w, runs)
	})

	mux.HandleFunc("GET /api/diff", func(w http.ResponseWriter, r *http.Request) {
		d, err := st.DiffRuns(r.Context(), r.URL.Query().Get("base"), r.URL.Query().Get("cand"), store.DefaultDiffMargin)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = WriteJSON(w, d)
	})

	return mux
}

func renderHTML(w http.ResponseWriter, tmpl *template.Template, data any) {
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(buf.Bytes())
}
