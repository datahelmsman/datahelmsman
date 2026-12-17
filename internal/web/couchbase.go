package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/datahelmsman/datahelmsman/internal/cb"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

func (s *Server) cbCollectionURL(conn, bucket, scope, collection, cursor string) string {
	u := s.connURL(conn) + "cbcollection?bucket=" + url.QueryEscape(bucket) + "&scope=" + url.QueryEscape(scope) + "&collection=" + url.QueryEscape(collection)
	if cursor != "" {
		u += "&cursor=" + url.QueryEscape(cursor)
	}
	return u
}

// cbLinks groups the collections by bucket.
func (s *Server) cbLinks(conn string, all []cb.Keyspace) (order []string, byBucket map[string][]ui.CBCollectionLink) {
	byBucket = map[string][]ui.CBCollectionLink{}
	for _, k := range all {
		if _, ok := byBucket[k.Bucket]; !ok {
			order = append(order, k.Bucket)
			byBucket[k.Bucket] = nil
		}
		byBucket[k.Bucket] = append(byBucket[k.Bucket], ui.CBCollectionLink{Name: k.Scope + "." + k.Collection, URL: s.cbCollectionURL(conn, k.Bucket, k.Scope, k.Collection, "")})
	}
	return order, byBucket
}

func (s *Server) cbHome(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	all, err := s.backend.CBKeyspaces(r.Context(), conn)
	if err != nil {
		s.fail(w, r, err, conn, "")
		return
	}
	page := ui.CBHomePage{Crumbs: s.crumbs(conn, "", ""), Title: s.backend.ConnectionName(conn)}
	order, by := s.cbLinks(conn, all)
	for _, b := range order {
		page.Buckets = append(page.Buckets, ui.CBHomeBucket{Name: b, Collections: by[b]})
	}
	s.workspace(w, r, http.StatusOK, page.Title, ui.CBHome(page))
}

func (s *Server) cbCollection(w http.ResponseWriter, r *http.Request) {
	conn, q := r.PathValue("conn"), r.URL.Query()
	bucket, scope, collection := q.Get("bucket"), q.Get("scope"), q.Get("collection")
	rows, err := s.backend.CBRead(r.Context(), conn, bucket, scope, collection, q.Get("cursor"))
	if err != nil {
		s.fail(w, r, err, conn, "")
		return
	}
	page := ui.CBCollectionPage{Crumbs: s.crumbs(conn, "", ""), Bucket: bucket, Scope: scope, Collection: collection, Rows: rows.Rows}
	if rows.Next != "" {
		page.NextURL = s.cbCollectionURL(conn, bucket, scope, collection, rows.Next)
	}
	s.workspace(w, r, http.StatusOK, bucket+"."+scope+"."+collection, ui.CBCollection(page))
}

// cbTree is the explorer's content: buckets, or the collections of one.
func (s *Server) cbTree(w http.ResponseWriter, r *http.Request) {
	conn, bucket := r.PathValue("conn"), r.URL.Query().Get("bucket")
	all, err := s.backend.CBKeyspaces(r.Context(), conn)
	if err != nil {
		s.treeFail(w, err, conn)
		return
	}
	order, by := s.cbLinks(conn, all)
	if bucket != "" {
		render(w, http.StatusOK, ui.CBCollectionTree(by[bucket]).Render())
		return
	}
	nodes := make([]ui.CBBucketNode, 0, len(order))
	for _, b := range order {
		nodes = append(nodes, ui.CBBucketNode{Name: b, TreeURL: s.connURL(conn) + "cbtree?bucket=" + url.QueryEscape(b)})
	}
	render(w, http.StatusOK, ui.CBConnectionTree(s.connURL(conn), nodes).Render())
}

func (s *Server) cbTab(r *http.Request, conn string) (ui.Tab, bool) {
	base := strings.TrimSuffix(s.connURL(conn), "/")
	switch r.URL.Path {
	case base + "/cbcollection":
		q := r.URL.Query()
		title := q.Get("bucket") + "." + q.Get("scope") + "." + q.Get("collection")
		key := r.URL.Path + "?bucket=" + url.QueryEscape(q.Get("bucket")) + "&scope=" + url.QueryEscape(q.Get("scope")) + "&collection=" + url.QueryEscape(q.Get("collection"))
		return ui.Tab{Key: key, URL: r.URL.RequestURI(), Title: title, Hint: title, Icon: "documents"}, q.Get("collection") != ""
	case base + "/", base:
		return ui.Tab{Key: r.URL.Path, URL: r.URL.RequestURI(), Title: "Buckets", Hint: "Buckets", Icon: "db"}, true
	}
	return ui.Tab{}, false
}

func (s *Server) cbConsolePanel(w http.ResponseWriter, r *http.Request) {
	render(w, http.StatusOK, ui.CBConsole(s.connURL(r.PathValue("conn"))+"cbconsole").Render())
}

func (s *Server) cbConsole(w http.ResponseWriter, r *http.Request) {
	conn, text := r.PathValue("conn"), strings.TrimSpace(r.PostFormValue("statement"))
	if text == "" {
		render(w, http.StatusOK, "")
		return
	}
	page, err := s.backend.CBExec(r.Context(), conn, text, s.opts.ReadOnly, s.opts.NoDelete)
	switch {
	case err == nil:
		render(w, http.StatusOK, ui.CQLConsoleResult(text, page.Columns, page.Rows, page.Next, false).Render())
	case errors.Is(err, service.ErrBadName), errors.Is(err, service.ErrReadOnlyConnection), errors.Is(err, cb.ErrForbidden), errors.Is(err, cb.ErrBadInput), errors.Is(err, cb.ErrStatement):
		render(w, http.StatusOK, ui.CQLConsoleResult(text, nil, nil, err.Error(), true).Render())
	default:
		s.fail(w, r, err, conn, "")
	}
}
