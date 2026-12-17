package web

import (
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/datahelmsman/datahelmsman/internal/kv"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/web/ui"
)

func (s *Server) keysURL(conn, pattern string) string {
	return s.connURL(conn) + "keys?pattern=" + url.QueryEscape(pattern)
}

func (s *Server) keyURL(conn, name string) string {
	return s.connURL(conn) + "key?name=" + url.QueryEscape(name)
}

func ttlText(ttl time.Duration) string {
	if ttl <= 0 {
		return "none"
	}
	return ttl.Round(time.Second).String()
}

// kvHome lists the keys of a key-value connection; it is also the start page.
func (s *Server) kvKeys(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	pattern := strings.TrimSpace(r.URL.Query().Get("pattern"))
	cursor, _ := strconv.ParseUint(r.URL.Query().Get("cursor"), 10, 64)
	keys, next, err := s.backend.KVScan(r.Context(), conn, pattern, cursor)
	if err != nil {
		s.fail(w, r, err, conn, "")
		return
	}
	page := ui.KVKeysPage{
		Crumbs: s.crumbs(conn, "", ""), Title: s.backend.ConnectionName(conn), Pattern: pattern,
		SearchAction: s.connURL(conn) + "keys", InfoURL: s.connURL(conn) + "kvinfo",
	}
	for _, key := range keys {
		page.Rows = append(page.Rows, ui.KVKeyRow{Name: key.Name, Type: key.Type, TTL: ttlText(key.TTL), OpenURL: s.keyURL(conn, key.Name)})
	}
	if next != 0 {
		page.NextURL = s.connURL(conn) + "keys?pattern=" + url.QueryEscape(pattern) + "&cursor=" + strconv.FormatUint(next, 10)
	}
	if info, err := s.backend.KVInfo(r.Context(), conn); err == nil {
		page.Stats = kvStats(info)
	}
	if !s.connReadOnly(r, conn) {
		page.NewAction = s.connURL(conn) + "key"
		if prefix, ok := strings.CutSuffix(pattern, "*"); ok && prefix != "" && !strings.ContainsAny(prefix, "*?[]\\") && !s.opts.NoDelete {
			page.DeletePrefixAction = s.connURL(conn) + "keys?prefix=" + url.QueryEscape(prefix)
			page.DeletePrefixLabel = "Delete all keys starting with " + prefix
		}
	}
	s.workspace(w, r, http.StatusOK, s.backend.ConnectionName(conn), ui.KVKeys(page))
}

func kvStats(info map[string]map[string]string) []ui.KVStat {
	var stats []ui.KVStat
	add := func(section, key, label string) {
		if v := info[section][key]; v != "" {
			stats = append(stats, ui.KVStat{Label: label, Value: v})
		}
	}
	add("server", "redis_version", "version")
	if v := info["server"]["valkey_version"]; v != "" {
		stats = append(stats, ui.KVStat{Label: "valkey", Value: v})
	}
	add("memory", "used_memory_human", "memory")
	add("clients", "connected_clients", "clients")
	add("stats", "total_commands_processed", "commands")
	for name, fields := range info {
		if strings.HasPrefix(name, "keyspace") {
			for db, value := range fields {
				stats = append(stats, ui.KVStat{Label: db, Value: value})
			}
		}
	}
	return stats
}

func (s *Server) kvInfoPage(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	info, err := s.backend.KVInfo(r.Context(), conn)
	if err != nil {
		s.fail(w, r, err, conn, "")
		return
	}
	names := make([]string, 0, len(info))
	for name := range info {
		names = append(names, name)
	}
	sort.Strings(names)
	sections := make([]ui.KVInfoSection, 0, len(names))
	for _, name := range names {
		section := ui.KVInfoSection{Name: name}
		keys := make([]string, 0, len(info[name]))
		for key := range info[name] {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			section.Rows = append(section.Rows, [2]string{key, info[name][key]})
		}
		sections = append(sections, section)
	}
	s.workspace(w, r, http.StatusOK, "Server info", ui.KVInfoPage(s.crumbs(conn, "", ""), sections))
}

// kvKey shows one key.
func (s *Server) kvKey(w http.ResponseWriter, r *http.Request) {
	conn, name := r.PathValue("conn"), r.URL.Query().Get("name")
	value, err := s.backend.KVGet(r.Context(), conn, name)
	if errors.Is(err, service.ErrKeyNotFound) {
		s.redirectWithFlash(w, r, s.keysURL(conn, ""), "That key no longer exists.")
		return
	}
	if err != nil {
		s.fail(w, r, err, conn, "")
		return
	}
	base := s.connURL(conn) + "key?name=" + url.QueryEscape(name)
	page := ui.KVKeyPage{
		Crumbs: s.crumbs(conn, "", ""), Name: name, Type: value.Type, TTL: ttlText(value.TTL), Size: strconv.FormatInt(value.Size, 10),
		String: value.String, Binary: value.Binary, Items: value.Items, Pairs: value.Pairs, Truncated: value.Truncated,
		PairHeads: [2]string{"field", "value"},
	}
	if value.Type == "zset" {
		page.PairHeads = [2]string{"member", "score"}
	}
	if value.TTL > 0 {
		page.TTLSeconds = strconv.Itoa(int(value.TTL.Round(time.Second) / time.Second))
	}
	for _, e := range value.Entries {
		page.Entries = append(page.Entries, ui.KVEntry{ID: e.ID, Fields: e.Fields})
	}
	if !s.connReadOnly(r, conn) {
		page.SetAction, page.TTLAction = base, s.connURL(conn)+"key/ttl?name="+url.QueryEscape(name)
		page.HashSetAction = s.connURL(conn) + "key/hash?name=" + url.QueryEscape(name)
		if !s.opts.NoDelete {
			page.DeleteAction = base
			page.HashDeleteAction = page.HashSetAction
		}
	}
	s.workspace(w, r, http.StatusOK, name, ui.KVKey(page))
}

// kvFinish reports the result of a change to a key.
func (s *Server) kvFinish(w http.ResponseWriter, r *http.Request, err error, conn, back, message string) {
	if errors.Is(err, service.ErrKeyNotFound) {
		s.redirectWithFlash(w, r, s.keysURL(conn, ""), "That key no longer exists.")
		return
	}
	s.finish(w, r, err, conn, "", "", back, back, message)
}

func ttlParam(raw string) (time.Duration, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, true
	}
	seconds, err := strconv.Atoi(raw)
	if err != nil || seconds < 1 || seconds > 10*365*24*3600 {
		return 0, false
	}
	return time.Duration(seconds) * time.Second, true
}

// kvCreate creates a string key, optionally with an expiry.
func (s *Server) kvCreate(w http.ResponseWriter, r *http.Request) {
	conn, name := r.PathValue("conn"), strings.TrimSpace(r.PostFormValue("name"))
	ttl, ok := ttlParam(r.PostFormValue("ttl"))
	if !ok {
		s.formError(w, r, http.StatusBadRequest, "The expiry must be a number of seconds.", s.keysURL(conn, ""))
		return
	}
	err := s.backend.KVSetString(r.Context(), conn, name, r.PostFormValue("value"), false)
	if err == nil && ttl > 0 {
		err = s.backend.KVSetTTL(r.Context(), conn, name, ttl)
	}
	s.kvFinish(w, r, err, conn, s.keyURL(conn, name), "Key saved!")
}

// kvSet replaces the value of a string key and keeps its expiry.
func (s *Server) kvSet(w http.ResponseWriter, r *http.Request) {
	conn, name := r.PathValue("conn"), r.URL.Query().Get("name")
	err := s.backend.KVSetString(r.Context(), conn, name, r.PostFormValue("value"), true)
	s.kvFinish(w, r, err, conn, s.keyURL(conn, name), "Key saved!")
}

func (s *Server) kvSetTTL(w http.ResponseWriter, r *http.Request) {
	conn, name := r.PathValue("conn"), r.URL.Query().Get("name")
	ttl, ok := ttlParam(r.PostFormValue("ttl"))
	if !ok {
		s.formError(w, r, http.StatusBadRequest, "The expiry must be a number of seconds.", s.keyURL(conn, name))
		return
	}
	err := s.backend.KVSetTTL(r.Context(), conn, name, ttl)
	s.kvFinish(w, r, err, conn, s.keyURL(conn, name), "Expiry saved!")
}

func (s *Server) kvHashSet(w http.ResponseWriter, r *http.Request) {
	conn, name := r.PathValue("conn"), r.URL.Query().Get("name")
	err := s.backend.KVHashSet(r.Context(), conn, name, r.PostFormValue("field"), r.PostFormValue("value"))
	s.kvFinish(w, r, err, conn, s.keyURL(conn, name), "Field saved!")
}

func (s *Server) kvHashDelete(w http.ResponseWriter, r *http.Request) {
	conn, name := r.PathValue("conn"), r.URL.Query().Get("name")
	err := s.backend.KVHashDelete(r.Context(), conn, name, r.URL.Query().Get("field"))
	s.kvFinish(w, r, err, conn, s.keyURL(conn, name), "Field deleted!")
}

func (s *Server) kvDelete(w http.ResponseWriter, r *http.Request) {
	conn := r.PathValue("conn")
	err := s.backend.KVDelete(r.Context(), conn, r.URL.Query().Get("name"))
	if errors.Is(err, service.ErrKeyNotFound) {
		err = nil
	}
	s.kvFinish(w, r, err, conn, s.keysURL(conn, ""), "Key deleted!")
}

func (s *Server) kvDeletePrefix(w http.ResponseWriter, r *http.Request) {
	conn, prefix := r.PathValue("conn"), r.URL.Query().Get("prefix")
	n, err := s.backend.KVDeletePrefix(r.Context(), conn, prefix)
	s.kvFinish(w, r, err, conn, s.keysURL(conn, ""), strconv.Itoa(n)+" keys deleted!")
}

// kvTree is the explorer's content of one level of the keyspace.
func (s *Server) kvTree(w http.ResponseWriter, r *http.Request) {
	conn, prefix := r.PathValue("conn"), r.URL.Query().Get("prefix")
	nodes, truncated, err := s.backend.KVTree(r.Context(), conn, prefix)
	if err != nil {
		s.treeFail(w, err, conn)
		return
	}
	out := make([]ui.KVTreeNode, 0, len(nodes))
	for _, n := range nodes {
		if n.Prefix != "" {
			out = append(out, ui.KVTreeNode{Name: n.Name, Count: strconv.Itoa(n.Count), Folder: true,
				OpenURL: s.keysURL(conn, n.Prefix+"*"), TreeURL: s.connURL(conn) + "kvtree?prefix=" + url.QueryEscape(n.Prefix)})
			continue
		}
		out = append(out, ui.KVTreeNode{Name: n.Name, OpenURL: s.keyURL(conn, n.Key)})
	}
	home := ""
	if prefix == "" {
		home = s.connURL(conn)
	}
	render(w, http.StatusOK, ui.KVTree(home, out, truncated).Render())
}

// kvConsolePanel is the form of the query panel.
func (s *Server) kvConsolePanel(w http.ResponseWriter, r *http.Request) {
	render(w, http.StatusOK, ui.KVConsole(s.connURL(r.PathValue("conn"))+"kvconsole").Render())
}

// kvConsole runs one command. Mistakes and refusals are answers, not errors
// of the request, so they show up in the output.
func (s *Server) kvConsole(w http.ResponseWriter, r *http.Request) {
	conn, command := r.PathValue("conn"), strings.TrimSpace(r.PostFormValue("command"))
	if command == "" {
		render(w, http.StatusOK, "")
		return
	}
	out, err := s.backend.KVExec(r.Context(), conn, command, s.opts.ReadOnly, s.opts.NoDelete)
	switch {
	case err == nil:
		render(w, http.StatusOK, ui.KVConsoleResult(command, out, false).Render())
	case errors.Is(err, service.ErrBadName), errors.Is(err, service.ErrReadOnlyConnection), errors.Is(err, kv.ErrCommand), errors.Is(err, kv.ErrBadInput):
		render(w, http.StatusOK, ui.KVConsoleResult(command, err.Error(), true).Render())
	default:
		s.fail(w, r, err, conn, "")
	}
}
