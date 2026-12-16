package chat

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ailelix/AgenTavern/internal/importer"
	"github.com/ailelix/AgenTavern/internal/llm"
	"github.com/ailelix/AgenTavern/internal/model"
	"github.com/ailelix/AgenTavern/internal/store"
)

type warnRecorder struct {
	mu    sync.Mutex
	warns []string
}

func (r *warnRecorder) Enabled(_ context.Context, lvl slog.Level) bool {
	return lvl >= slog.LevelWarn
}

func (r *warnRecorder) Handle(_ context.Context, rec slog.Record) error {
	if rec.Level >= slog.LevelWarn {
		var b strings.Builder
		b.WriteString(rec.Message)
		rec.Attrs(func(a slog.Attr) bool {
			b.WriteByte(' ')
			b.WriteString(a.Key)
			b.WriteByte('=')
			b.WriteString(a.Value.String())
			return true
		})
		r.mu.Lock()
		r.warns = append(r.warns, b.String())
		r.mu.Unlock()
	}
	return nil
}

func (r *warnRecorder) WithAttrs(_ []slog.Attr) slog.Handler { return r }
func (r *warnRecorder) WithGroup(_ string) slog.Handler      { return r }

func (r *warnRecorder) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.warns...)
}

func setupRealSampleService(t *testing.T) (*Service, *store.Store, *warnRecorder) {
	t.Helper()
	ctx := context.Background()

	dsn := filepath.Join(t.TempDir(), "sample.db")
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if sqlDB, err := db.DB(); err == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	if err := model.Migrate(db); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	st := store.New(db)
	prov := &model.Provider{
		Name:    "Fake",
		Source:  model.SourceCustomOpenAIChat,
		Secrets: model.ProviderSecrets{APIKey: "sk-sample-test"},
	}
	if err := st.CreateProvider(ctx, prov); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	prof := &model.ModelProfile{
		Name:       "Fake",
		ProviderID: prov.ID,
		ModelID:    "gpt-test",
	}
	if err := st.CreateProfile(ctx, prof); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	if err := st.PutSetting(ctx, store.SettingDefaultProfile, strconv.FormatUint(prof.ID, 10)); err != nil {
		t.Fatalf("PutSetting: %v", err)
	}

	rec := &warnRecorder{}
	prev := slog.Default()
	slog.SetDefault(slog.New(rec))
	t.Cleanup(func() { slog.SetDefault(prev) })

	svc := New(st, slog.New(rec))
	return svc, st, rec
}

func importRealSampleCard(t *testing.T, st *store.Store, path string) *importer.Result {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Skipf("real sample missing or inaccessible (%s): %v", path, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read sample %s: %v", path, err)
	}
	im := importer.New(st, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	res, err := im.ImportFile(context.Background(), filepath.Base(path), data)
	if err != nil {
		t.Fatalf("ImportFile %s: %v", filepath.Base(path), err)
	}
	return res
}

func TestPTRealSampleLord(t *testing.T) {
	samplePath := filepath.Join("..", "..", ".temp", "testdata", "领主大人", "领主大人喵手枪版.png")
	svc, st, rec := setupRealSampleService(t)
	res := importRealSampleCard(t, st, samplePath)

	if res.Report.PromptTemplate == nil || len(res.Report.PromptTemplate.Features) == 0 {
		t.Fatalf("expected PromptTemplate features in import report")
	}

	ctx := context.Background()
	chatObj, err := svc.CreateChat(ctx, res.ID, nil, nil)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	var capturedReq llm.Request
	svc.run = func(_ context.Context, _ *llm.Target, req llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
		capturedReq = req
		ch := make(chan llm.Event, 2)
		ch <- llm.Event{Kind: llm.EventText, Text: "ok"}
		ch <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
		close(ch)
		return ch, nil
	}

	evCh, err := svc.Send(ctx, chatObj.ID, "今天想找影葵聊聊情报。")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	_ = drainDoneMessage(t, evCh)
	_ = svc.WaitJobs(ctx, chatObj.ID)

	if warns := rec.list(); len(warns) > 0 {
		t.Fatalf("unexpected warnings/errors during Lord sample turn: %v", warns)
	}

	if len(capturedReq.Messages) == 0 {
		t.Fatalf("expected non-empty request messages")
	}
	lastMsg := capturedReq.Messages[len(capturedReq.Messages)-1]
	tail := lastMsg.Parts[len(lastMsg.Parts)-1].Text
	var foundInTool bool
	for _, m := range capturedReq.Messages {
		if m.Role == "tool" {
			for _, p := range m.Parts {
				if p.ToolResult != nil && strings.Contains(p.ToolResult.Output, "影葵") {
					foundInTool = true
				}
			}
		}
	}
	if !strings.Contains(tail, "影葵") && !foundInTool {
		t.Fatalf("expected dynamic profile for 影葵 in ④ or lore_read pseudo-call")
	}
	if !strings.Contains(tail, "影葵") {
		t.Fatalf("expected [EJS]动态人设加载控制器 (@@preprocessing + getwi) output for 影葵 in ④")
	}
}

func TestPTRealSampleTauriCards(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("cannot resolve user home: %v", err)
	}
	charDir := filepath.Join(home, ".local", "share", "com.tauritavern.client", "data", "default-user", "characters")
	files := []string{
		"欲望风俗店V1.3.4.png",
		"DK-07.png",
		"JK-01.png",
	}

	for _, fn := range files {
		t.Run(fn, func(t *testing.T) {
			path := filepath.Join(charDir, fn)
			svc, st, rec := setupRealSampleService(t)
			res := importRealSampleCard(t, st, path)

			if res.Report.PromptTemplate == nil || len(res.Report.PromptTemplate.Features) == 0 {
				t.Fatalf("expected PromptTemplate features in import report for %s", fn)
			}

			ctx := context.Background()
			chatObj, err := svc.CreateChat(ctx, res.ID, nil, nil)
			if err != nil {
				t.Fatalf("CreateChat(%s): %v", fn, err)
			}

			var sawRequest bool
			svc.run = func(_ context.Context, _ *llm.Target, req llm.Request, _ []llm.Tool, _ int, _ string) (<-chan llm.Event, error) {
				sawRequest = len(req.Messages) > 0
				ch := make(chan llm.Event, 2)
				ch <- llm.Event{Kind: llm.EventText, Text: "ok"}
				ch <- llm.Event{Kind: llm.EventDone, Finish: "stop"}
				close(ch)
				return ch, nil
			}

			evCh, err := svc.Send(ctx, chatObj.ID, "继续当前互动。")
			if err != nil {
				t.Fatalf("Send(%s): %v", fn, err)
			}
			_ = drainDoneMessage(t, evCh)
			_ = svc.WaitJobs(ctx, chatObj.ID)

			if !sawRequest {
				t.Fatalf("expected assembled LLM request for %s", fn)
			}
			if warns := rec.list(); len(warns) > 0 {
				t.Fatalf("unexpected warnings/errors for %s: %v", fn, warns)
			}
		})
	}
}
