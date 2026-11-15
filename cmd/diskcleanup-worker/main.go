package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	ID      any             `json:"id"`
}

type settings struct {
	Enabled         bool   `json:"enabled"`
	IntervalSec     int    `json:"intervalSec"`
	StalledSec      int    `json:"stalledSec"`
	ScanOrphans     bool   `json:"scanOrphans"`
	OrphanMaxEntries int   `json:"orphanMaxEntries"`
	OrphanMaxDepth  int    `json:"orphanMaxDepth"`
	NotifyURL       string `json:"notifyURL"`
	NotifyOnChange  bool   `json:"notifyOnChange"`
}

type reportEntry struct {
	Time      string   `json:"time"`
	Kind      string   `json:"kind"`
	Hash      string   `json:"hash,omitempty"`
	Name      string   `json:"name,omitempty"`
	ClientID  string   `json:"clientId,omitempty"`
	Directory string   `json:"directory,omitempty"`
	Label     string   `json:"label,omitempty"`
	Suggested []string `json:"suggested,omitempty"`
}

type hostReply struct {
	result json.RawMessage
	err    string
}

var (
	mu       sync.Mutex
	nextHost = int64(1)
	pending  = map[int64]chan hostReply{}
	outMu    sync.Mutex
)

const reportLimit = 200
const primaryClientID = "local-rtorrent"

func main() {
	go loopScan()
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 0, 64*1024), 8<<20)
	for in.Scan() {
		line := append([]byte(nil), in.Bytes()...)
		if len(line) == 0 {
			continue
		}
		var probe map[string]json.RawMessage
		if err := json.Unmarshal(line, &probe); err != nil {
			continue
		}
		if _, hasMethod := probe["method"]; !hasMethod {
			var resp struct {
				ID     any             `json:"id"`
				Result json.RawMessage `json:"result"`
				Error  *struct {
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(line, &resp); err != nil {
				continue
			}
			idNum, ok := asInt64(resp.ID)
			if !ok {
				continue
			}
			mu.Lock()
			ch := pending[idNum]
			delete(pending, idNum)
			mu.Unlock()
			if ch == nil {
				continue
			}
			msg := ""
			if resp.Error != nil {
				msg = resp.Error.Message
			}
			ch <- hostReply{result: resp.Result, err: msg}
			continue
		}
		var req request
		if err := json.Unmarshal(line, &req); err != nil {
			continue
		}
		go handleRequest(req)
	}
}

func handleRequest(req request) {
	switch req.Method {
	case "fleet.handshake", "fleet.ping", "ext.activate", "ext.deactivate", "ext.health", "ext.upgrade":
		reply(req.ID, map[string]any{"ok": true})
	case "fleet.shutdown":
		reply(req.ID, map[string]any{"ok": true})
		os.Exit(0)
	case "ext.diskcleanup.getSettings":
		st, err := loadSettings()
		if err != nil {
			replyErr(req.ID, err.Error())
			return
		}
		reply(req.ID, publicSettings(st))
	case "ext.diskcleanup.saveSettings":
		handleSave(req.ID, req.Params)
	case "ext.diskcleanup.scan":
		res, err := scanOnce()
		if err != nil {
			replyErr(req.ID, err.Error())
			return
		}
		reply(req.ID, res)
	case "ext.diskcleanup.listReport":
		list, err := loadReport()
		if err != nil {
			replyErr(req.ID, err.Error())
			return
		}
		reply(req.ID, map[string]any{"entries": list})
	case "ext.diskcleanup.clearReport":
		if err := saveReport(nil); err != nil {
			replyErr(req.ID, err.Error())
			return
		}
		reply(req.ID, map[string]any{"ok": true})
	case "ext.diskcleanup.applySuggested":
		handleApply(req.ID, req.Params)
	default:
		replyErr(req.ID, fmt.Sprintf("method not found: %s", req.Method))
	}
}

func handleSave(id any, params json.RawMessage) {
	var p settings
	if err := json.Unmarshal(params, &p); err != nil {
		replyErr(id, "invalid settings")
		return
	}
	st := normalizeSettings(p)
	if err := saveSettings(&st); err != nil {
		replyErr(id, err.Error())
		return
	}
	reply(id, publicSettings(st))
}

func handleApply(id any, params json.RawMessage) {
	var p struct {
		Hash    string `json:"hash"`
		Action  string `json:"action"`
		Confirm bool   `json:"confirm"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		replyErr(id, "invalid params")
		return
	}
	hash := strings.ToUpper(strings.TrimSpace(p.Hash))
	action := strings.ToLower(strings.TrimSpace(p.Action))
	if err := validateApply(hash, action, p.Confirm); err != nil {
		replyErr(id, err.Error())
		return
	}
	if _, err := hostCall("fleet.torrents.action", map[string]any{
		"action": action,
		"hashes": []string{hash},
	}); err != nil {
		replyErr(id, err.Error())
		return
	}
	reply(id, map[string]any{"ok": true, "hash": hash, "action": action})
}

func publicSettings(st settings) map[string]any {
	return map[string]any{
		"enabled":          st.Enabled,
		"intervalSec":      st.IntervalSec,
		"stalledSec":       st.StalledSec,
		"scanOrphans":      st.ScanOrphans,
		"orphanMaxEntries": st.OrphanMaxEntries,
		"orphanMaxDepth":   st.OrphanMaxDepth,
		"notifyURL":        st.NotifyURL,
		"notifyOnChange":   st.NotifyOnChange,
	}
}

func normalizeSettings(p settings) settings {
	if p.IntervalSec < 15 || p.IntervalSec > 86400 {
		p.IntervalSec = 60
	}
	if p.StalledSec < 60 || p.StalledSec > 86400*7 {
		p.StalledSec = 1800
	}
	if p.OrphanMaxEntries < 10 || p.OrphanMaxEntries > 2000 {
		p.OrphanMaxEntries = 200
	}
	if p.OrphanMaxDepth < 1 || p.OrphanMaxDepth > 8 {
		p.OrphanMaxDepth = 3
	}
	p.NotifyURL = strings.TrimSpace(p.NotifyURL)
	return p
}

func loopScan() {
	time.Sleep(3 * time.Second)
	for {
		st, err := loadSettings()
		interval := 60
		if err == nil && st.IntervalSec > 0 {
			interval = st.IntervalSec
		}
		if err == nil && st.Enabled {
			_, _ = scanOnce()
		}
		time.Sleep(time.Duration(interval) * time.Second)
	}
}

func scanOnce() (map[string]any, error) {
	st, err := loadSettings()
	if err != nil {
		return nil, err
	}
	raw, err := hostCall("fleet.torrents.list", map[string]any{"allClients": true})
	if err != nil {
		return nil, err
	}
	var wrap struct {
		Torrents []struct {
			Hash      string `json:"hash"`
			Name      string `json:"name"`
			State     string `json:"state"`
			Complete  bool   `json:"complete"`
			DownRate  int64  `json:"downRate"`
			Directory string `json:"directory"`
			ClientID  string `json:"clientId"`
			Label     string `json:"label"`
		} `json:"torrents"`
	}
	_ = json.Unmarshal(raw, &wrap)

	now := time.Now().UTC()
	stalledMap, _ := loadStalledSince()
	nextStalled := map[string]string{}
	var findings []finding
	dirs := make([]string, 0, len(wrap.Torrents))

	for _, t := range wrap.Torrents {
		snap := torrentSnap{
			Hash: t.Hash, Name: t.Name, State: t.State, Complete: t.Complete,
			DownRate: t.DownRate, Directory: t.Directory, ClientID: t.ClientID, Label: t.Label,
		}
		if d := strings.TrimSpace(t.Directory); d != "" {
			dirs = append(dirs, d)
		}
		missing := false
		if strings.TrimSpace(t.Directory) != "" {
			if _, err := hostCall("fleet.files.list", map[string]any{"path": t.Directory}); err != nil {
				missing = true
			}
		}
		key := stallKey(t.ClientID, t.Hash)
		var since time.Time
		if looksStalled(snap, strings.ToLower(strings.TrimSpace(t.State))) {
			if prev, ok := stalledMap[key]; ok {
				if ts, err := time.Parse(time.RFC3339, prev); err == nil {
					since = ts
				}
			}
			if since.IsZero() {
				since = now
			}
			nextStalled[key] = since.UTC().Format(time.RFC3339)
		}
		findings = append(findings, classifyTorrent(snap, missing, since, now, st.StalledSec)...)
	}
	_ = saveStalledSince(nextStalled)

	if st.ScanOrphans {
		orphans, err := scanOrphans(st.OrphanMaxDepth, st.OrphanMaxEntries, dirs)
		if err == nil {
			findings = append(findings, orphans...)
		}
	}

	prev, _ := loadReport()
	prevKeys := map[string]struct{}{}
	for _, e := range prev {
		prevKeys[e.Kind+"|"+e.Hash+"|"+e.Directory] = struct{}{}
	}
	entries := make([]reportEntry, 0, len(findings))
	newCount := 0
	byKind := map[string]int{}
	for _, f := range findings {
		e := reportEntry{
			Time: now.Format(time.RFC3339), Kind: f.Kind, Hash: f.Hash, Name: f.Name,
			ClientID: f.ClientID, Directory: f.Directory, Label: f.Label, Suggested: f.Suggested,
		}
		entries = append(entries, e)
		byKind[f.Kind]++
		k := f.Kind + "|" + f.Hash + "|" + f.Directory
		if _, ok := prevKeys[k]; !ok {
			newCount++
		}
	}
	if err := saveReport(entries); err != nil {
		return nil, err
	}

	changed := newCount > 0 || len(entries) != len(prev)
	if strings.TrimSpace(st.NotifyURL) != "" && (newCount > 0 || (st.NotifyOnChange && changed)) {
		_ = notifyWebhook(st.NotifyURL, len(entries), byKind, entries)
	}

	return map[string]any{
		"count":    len(entries),
		"byKind":   byKind,
		"newCount": newCount,
		"entries":  entries,
	}, nil
}

func scanOrphans(maxDepth, maxEntries int, torrentDirs []string) ([]finding, error) {
	raw, err := hostCall("fleet.files.roots", map[string]any{})
	if err != nil {
		return nil, err
	}
	var wrap struct {
		Roots []string `json:"roots"`
	}
	_ = json.Unmarshal(raw, &wrap)
	var out []finding
	type node struct {
		path  string
		depth int
	}
	queue := make([]node, 0, len(wrap.Roots))
	for _, r := range wrap.Roots {
		queue = append(queue, node{path: r, depth: 0})
	}
	seen := 0
	for len(queue) > 0 && seen < maxEntries {
		n := queue[0]
		queue = queue[1:]
		if n.depth >= maxDepth {
			continue
		}
		listRaw, err := hostCall("fleet.files.list", map[string]any{"path": n.path})
		if err != nil {
			continue
		}
		var listed struct {
			Entries []struct {
				Name  string `json:"name"`
				Path  string `json:"path"`
				IsDir bool   `json:"isDir"`
			} `json:"entries"`
		}
		_ = json.Unmarshal(listRaw, &listed)
		for _, e := range listed.Entries {
			if seen >= maxEntries {
				break
			}
			p := strings.TrimSpace(e.Path)
			if p == "" {
				p = filepath.Join(n.path, e.Name)
			}
			seen++
			if isOrphanPath(p, wrap.Roots, torrentDirs) {
				out = append(out, finding{
					Kind: kindOrphan, Name: e.Name, Directory: p, ClientID: "",
				})
			}
			if e.IsDir && n.depth+1 < maxDepth {
				queue = append(queue, node{path: p, depth: n.depth + 1})
			}
		}
	}
	return out, nil
}

func notifyWebhook(url string, count int, byKind map[string]int, sample []reportEntry) error {
	if len(sample) > 5 {
		sample = sample[:5]
	}
	body, _ := json.Marshal(map[string]any{
		"source":  "org.fleet.diskcleanup",
		"count":   count,
		"byKind":  byKind,
		"sample":  sample,
	})
	_, err := hostCall("fleet.http.fetch", map[string]any{
		"url":     url,
		"method":  "POST",
		"headers": map[string]string{"Content-Type": "application/json"},
		"body":    string(body),
	})
	return err
}

func stallKey(clientID, hash string) string {
	if strings.TrimSpace(clientID) == "" {
		clientID = primaryClientID
	}
	return clientID + ":" + strings.ToUpper(strings.TrimSpace(hash))
}

func loadSettings() (settings, error) {
	raw, err := hostCall("fleet.storage.get", map[string]any{"key": "settings"})
	if err != nil {
		return settings{}, err
	}
	st := settings{IntervalSec: 60, StalledSec: 1800, OrphanMaxEntries: 200, OrphanMaxDepth: 3}
	if string(raw) == "null" || len(raw) == 0 {
		return st, nil
	}
	_ = json.Unmarshal(raw, &st)
	return normalizeSettings(st), nil
}

func saveSettings(st *settings) error {
	_, err := hostCall("fleet.storage.put", map[string]any{"key": "settings", "value": publicSettings(*st)})
	return err
}

func loadReport() ([]reportEntry, error) {
	raw, err := hostCall("fleet.storage.get", map[string]any{"key": "report"})
	if err != nil {
		return nil, err
	}
	if string(raw) == "null" || len(raw) == 0 {
		return []reportEntry{}, nil
	}
	var list []reportEntry
	_ = json.Unmarshal(raw, &list)
	return list, nil
}

func saveReport(list []reportEntry) error {
	if list == nil {
		list = []reportEntry{}
	}
	if len(list) > reportLimit {
		list = list[:reportLimit]
	}
	_, err := hostCall("fleet.storage.put", map[string]any{"key": "report", "value": list})
	return err
}

func loadStalledSince() (map[string]string, error) {
	raw, err := hostCall("fleet.storage.get", map[string]any{"key": "stalledSince"})
	if err != nil {
		return map[string]string{}, err
	}
	out := map[string]string{}
	if string(raw) == "null" || len(raw) == 0 {
		return out, nil
	}
	_ = json.Unmarshal(raw, &out)
	if out == nil {
		out = map[string]string{}
	}
	return out, nil
}

func saveStalledSince(m map[string]string) error {
	if m == nil {
		m = map[string]string{}
	}
	_, err := hostCall("fleet.storage.put", map[string]any{"key": "stalledSince", "value": m})
	return err
}

func hostCall(method string, params any) (json.RawMessage, error) {
	ch := make(chan hostReply, 1)
	mu.Lock()
	id := nextHost
	nextHost++
	pending[id] = ch
	mu.Unlock()
	b, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method, "params": params, "id": id})
	if err != nil {
		mu.Lock()
		delete(pending, id)
		mu.Unlock()
		return nil, err
	}
	outMu.Lock()
	fmt.Fprintf(os.Stdout, "%s\n", b)
	outMu.Unlock()
	select {
	case reply := <-ch:
		if reply.err != "" {
			return nil, fmt.Errorf("%s", reply.err)
		}
		if len(reply.result) == 0 {
			return json.RawMessage("null"), nil
		}
		return reply.result, nil
	case <-time.After(60 * time.Second):
		mu.Lock()
		delete(pending, id)
		mu.Unlock()
		return nil, fmt.Errorf("host call timeout")
	}
}

func reply(id any, result any) {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "result": result, "id": id})
	outMu.Lock()
	fmt.Fprintf(os.Stdout, "%s\n", b)
	outMu.Unlock()
}

func replyErr(id any, msg string) {
	b, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"error":   map[string]any{"code": -32000, "message": msg},
		"id":      id,
	})
	outMu.Lock()
	fmt.Fprintf(os.Stdout, "%s\n", b)
	outMu.Unlock()
}

func asInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case int64:
		return n, true
	case int:
		return int64(n), true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	default:
		return 0, false
	}
}
