package admin

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Connect a replica before publication. Its subscription must read the replica's
// active version, never drafts or the publisher's unrefreshed store head.
func watchSchema(t *testing.T, source *Workspace) func() {
	t.Helper()
	opts := source.options
	opts.Base.Refresh = 10 * time.Millisecond
	const registered = `query Registered($id: ID!){...Selection} fragment Selection on Query{probes(id:$id){id}}`
	opts.Base.Documents = []string{registered, registered}
	digest := sha256.Sum256([]byte(registered))
	documents := `[{"fragments":[{"name":"Selection","typeCondition":"Query"}],"operations":[{"name":"Registered","operation":"query","variables":["$id: ID!"]}],"sourceHash":"` + hex.EncodeToString(digest[:]) + `"}]`
	var revoked atomic.Bool
	opts.Identify = func(context.Context) (string, error) {
		if revoked.Load() {
			return "", nil
		}
		return "alice", nil
	}
	w, err := OpenWorkspace(t.Context(), source.store.db, source.store.d, opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.live.Load().engine.Subscribe(t.Context(), `subscription{probes{id}}`, "", nil); err == nil || err.Error() != "unregistered document" {
		t.Fatal(err)
	}
	const catalog = `{engineConfig(module:"shop"){loadedDocuments{sourceHash operations{name operation variables} fragments{name typeCondition}}}}`
	data, es := query(t, w, catalog)
	raw, _ := json.Marshal(data)
	if len(es) > 0 || string(raw) != `{"engineConfig":{"loadedDocuments":`+documents+`}}` {
		t.Fatal(string(raw), es)
	}
	server := httptest.NewServer(w)
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, "POST", server.URL, strings.NewReader(`{"query":"subscription{...Watch} fragment Watch on Subscription{snapshot:engineConfig(module:\"shop\"){loadedRevision loadedSources generation coordinateHash loadedDocuments{sourceHash operations{name operation variables} fragments{name typeCondition}} resources{table fields}}}"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	res, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	if res.StatusCode != 200 {
		t.Fatal(res.Status)
	}
	scanner := bufio.NewScanner(res.Body)
	next := func() string {
		t.Helper()
		for scanner.Scan() {
			if data, ok := strings.CutPrefix(scanner.Text(), "data: "); ok {
				return data
			}
		}
		t.Fatal("stream closed", scanner.Err())
		return ""
	}
	frame := func(rev, gen, fields string) string {
		t.Helper()
		data := next()
		var out struct {
			Data struct {
				Snapshot struct{ CoordinateHash string }
			}
		}
		if err := json.Unmarshal([]byte(data), &out); err != nil {
			t.Fatal(data, err)
		}
		hash := out.Data.Snapshot.CoordinateHash
		if _, err := hex.DecodeString(hash); err != nil || len(hash) != 64 {
			t.Fatal(data)
		}
		want := `{"data":{"snapshot":{"coordinateHash":"` + hash + `","generation":"` + gen + `","loadedDocuments":` + documents + `,"loadedRevision":"` + rev + `","loadedSources":["shop"],"resources":[{"fields":` + fields + `,"table":"console_probes"}]}}}`
		if data != want {
			t.Fatalf("got %s want %s", data, want)
		}
		return hash
	}
	hash := frame("0", "1", `["id","secret"]`)
	if err = w.Reload(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if frame("0", "2", `["id","secret"]`) != hash {
		t.Fatal("unstable coordinates")
	}
	return func() {
		if err := w.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
		if frame("2", "3", `["id"]`) == hash {
			t.Fatal("stale coordinates")
		}
		revoked.Store(true)
		data := next()
		if !strings.Contains(data, "configuration access denied") || strings.Contains(data, "console_probes") || strings.Contains(data, "Registered") {
			t.Fatal(data)
		}
		if next() != "{}" || !scanner.Scan() || scanner.Text() != "" || scanner.Scan() || scanner.Err() != nil {
			t.Fatal("missing completion")
		}
		cancel()
	}
}

// GraphJin serv/artifact_overlay_test.go:593,619,633. The management
// projection contains signatures and the complete source digest, never a
// shortened copy of the document. Publish through a different workspace.
func checkDocumentPublication(t *testing.T, source *Workspace) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	opts := source.options
	opts.Module = "documents"
	opts.Base.MaxRegisteredDefinitions = 1
	if opts.File != "" {
		opts.File += ".documents"
	}
	opts.Base.Refresh = 15 * time.Millisecond
	open := func() *Workspace {
		w, err := OpenWorkspace(ctx, source.store.db, source.store.d, opts)
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	publisher := open()
	opts.Poll = 25 * time.Millisecond
	replica := open()
	const selection = `{engineConfig(module:"documents"){loadedRevision loadedDocuments{sourceHash operations{name}}}}`
	stream, err := replica.live.Load().engine.Subscribe(ctx, "subscription"+selection, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	next := func(want string) {
		t.Helper()
		select {
		case res := <-stream:
			if res == nil || len(res.Errors) != 0 {
				t.Fatal(res)
			}
			got, err := json.Marshal(res.Data)
			if err != nil || string(got) != want {
				t.Fatal(string(got), want, err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	const empty = `{"engineConfig":{"loadedDocuments":[],"loadedRevision":"0"}}`
	next(empty)
	doc := "query external_projection { users:probes { id } } # " + strings.Repeat("内容", 100)
	save := `mutation{saveEngineConfigDraft(input:{module:"documents",expectedRevision:"0",document:{documents:[` + strconv.Quote(doc) + `]}}){revision}}`
	if data, errs := query(t, publisher, save); len(errs) != 0 || data["saveEngineConfigDraft"].(map[string]any)["revision"] != "1" {
		t.Fatal(data, errs)
	}
	data, errs := query(t, replica, selection)
	if raw, _ := json.Marshal(data); len(errs) != 0 || string(raw) != empty {
		t.Fatal(string(raw), errs)
	}
	publish := func(revision, id string) string {
		return `mutation{publishEngineConfig(input:{module:"documents",expectedRevision:"` + revision + `",sourceRevision:"` + revision + `",previewId:"` + id + `"}){revision}}`
	}
	review := func(text string) string { return previewID(t, publisher, `{documents:[`+strconv.Quote(text)+`]}`) }
	firstID := review(doc)
	if data, errs = query(t, publisher, publish("1", firstID)); len(errs) != 0 || data["publishEngineConfig"].(map[string]any)["revision"] != "2" {
		t.Fatal(data, errs)
	}
	hash := sha256.Sum256([]byte(doc))
	next(`{"engineConfig":{"loadedDocuments":[{"operations":[{"name":"external_projection"}],"sourceHash":"` + hex.EncodeToString(hash[:]) + `"}],"loadedRevision":"2"}}`)
	if got, errs := query(t, replica, doc); len(errs) != 0 || len(got["users"].([]any)) != 0 {
		t.Fatal(got, errs)
	}
	if _, errs := query(t, replica, strings.TrimSuffix(doc, strings.Repeat("内容", 99))); len(errs) != 1 || errs[0]["message"] != "unregistered document" {
		t.Fatal(errs)
	}
	// The same active generation must reuse its directory. A changed
	// publication replaces it atomically and invalidates the old source.
	before := replica.live.Load()
	docs, err := before.documents()
	if err != nil || len(docs) != 1 {
		t.Fatal(err, docs)
	}
	if err := replica.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	reused, err := replica.live.Load().documents()
	if err != nil || len(reused) != 1 || &docs[0] != &reused[0] {
		t.Fatal(err, reused)
	}
	const over = `mutation{saveEngineConfigDraft(input:{module:"documents",expectedRevision:"2",document:{documents:["query A{probes{id}}","query B{probes{id}}"]}}){revision}}`
	if data, errs := query(t, publisher, over); len(errs) != 0 || data["saveEngineConfigDraft"].(map[string]any)["revision"] != "3" {
		t.Fatal(data, errs)
	}
	active := publisher.live.Load()
	if _, errs := query(t, publisher, publish("3", review(doc))); len(errs) != 1 || !strings.Contains(errs[0]["message"].(string), "exceeds 1 definitions") {
		t.Fatal(errs)
	}
	if publisher.live.Load() != active || replica.live.Load() != before {
		t.Fatal("rejected publication replaced active directory")
	}
	const replacement = "query external_projection { probes { id } }"
	const preview = `{previewEngineConfig(input:{module:"documents",document:{documents:[%s]}}){addedDocuments{sourceHash operations{name}} removedDocuments{sourceHash operations{name}}}}`
	for _, text := range []string{doc, replacement} {
		got, errs := query(t, publisher, strings.Replace(preview, "%s", strconv.Quote(text), 1))
		want := `{"previewEngineConfig":{"addedDocuments":[],"removedDocuments":[]}}`
		if text == replacement {
			sum := sha256.Sum256([]byte(text))
			want = `{"previewEngineConfig":{"addedDocuments":[{"operations":[{"name":"external_projection"}],"sourceHash":"` + hex.EncodeToString(sum[:]) + `"}],"removedDocuments":[{"operations":[{"name":"external_projection"}],"sourceHash":"` + hex.EncodeToString(hash[:]) + `"}]}}`
		}
		if raw, err := json.Marshal(got); err != nil || len(errs) > 0 || string(raw) != want || publisher.live.Load() != active {
			t.Fatal(string(raw), errs, err)
		}
	}
	save = strings.Replace(strings.Replace(save, `expectedRevision:"0"`, `expectedRevision:"3"`, 1), strconv.Quote(doc), strconv.Quote(replacement), 1)
	if _, errs := query(t, publisher, save); len(errs) > 0 {
		t.Fatal(errs)
	}
	if _, errs := query(t, publisher, publish("4", firstID)); len(errs) != 1 || errs[0]["message"] != errPreview.Error() {
		t.Fatal(errs)
	}
	if _, errs := query(t, publisher, publish("4", review(doc))); len(errs) != 1 || errs[0]["message"] != errPreview.Error() {
		t.Fatal(errs)
	}
	if publisher.live.Load() != active || replica.live.Load() != before {
		t.Fatal("invalid preview replaced active directory")
	}
	if _, errs := query(t, publisher, publish("4", review(replacement))); len(errs) > 0 {
		t.Fatal(errs)
	}
	hash = sha256.Sum256([]byte(replacement))
	next(`{"engineConfig":{"loadedDocuments":[{"operations":[{"name":"external_projection"}],"sourceHash":"` + hex.EncodeToString(hash[:]) + `"}],"loadedRevision":"5"}}`)
	if _, errs := query(t, replica, doc); len(errs) != 1 || errs[0]["message"] != "unregistered document" {
		t.Fatal(errs)
	}
	if got, errs := query(t, replica, replacement); len(errs) != 0 || len(got["probes"].([]any)) != 0 {
		t.Fatal(got, errs)
	}

	// A connected business subscriber may not retain a superseded allowlist.
	// An alias that looks like a management field must not bypass retirement.
	const watch = "subscription Watch { engineConfig:probes { id } }"
	change := func(rev, text string) {
		t.Helper()
		body := "{documents:[" + strconv.Quote(text) + "]}"
		result := mustQuery(t, publisher, `mutation{saveEngineConfigDraft(input:{module:"documents",expectedRevision:"`+rev+`",document:`+body+`}){revision}}`)
		draft := result["saveEngineConfigDraft"].(map[string]any)["revision"].(string)
		mustQuery(t, publisher, publish(draft, review(text)))
		if err := replica.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
	}
	change("5", watch)
	old := replica.live.Load().engine
	business, err := old.Subscribe(ctx, "", "Watch", nil)
	if err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		select {
		case res := <-business:
			raw, err := json.Marshal(res)
			if err != nil || string(raw) != want {
				t.Fatal(string(raw), err)
			}
		case <-time.After(time.Second):
			t.Fatal("business subscription stalled")
		}
	}
	check(`{"data":{"engineConfig":[]}}`)
	if err := replica.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := source.store.db.Exec("INSERT INTO console_probes(id) VALUES(731)"); err != nil {
		t.Fatal(err)
	}
	defer source.store.db.Exec("DELETE FROM console_probes WHERE id=731")
	check(`{"data":{"engineConfig":[{"id":"731"}]}}`)
	change("7", replacement)
	select {
	case res, ok := <-business:
		if ok {
			t.Fatal("retired subscription emitted data", res)
		}
	case <-time.After(time.Second):
		t.Fatal("retired subscription still active")
	}
	if res := old.Execute(ctx, "{probes{id}}", "", nil); len(res.Errors) != 1 || !strings.Contains(res.Errors[0].Message, "reconnect") {
		t.Fatal(res)
	}
	if _, err := old.Subscribe(ctx, "", "Watch", nil); err == nil {
		t.Fatal("stale connection accepted subscription")
	}
	if _, err := replica.live.Load().engine.Subscribe(ctx, watch, "Watch", nil); err == nil || err.Error() != "unregistered document" {
		t.Fatal(err)
	}
	if got := mustQuery(t, replica, replacement); len(got["probes"].([]any)) != 1 || got["probes"].([]any)[0].(map[string]any)["id"] != "731" {
		t.Fatal(got)
	}
}
