package notify

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aland685/keepalived-panel/internal/config"
)

func TestQmsgSend(t *testing.T) {
	var gotPath, gotMsg, gotQQ string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_ = r.ParseForm()
		gotMsg = r.FormValue("msg")
		gotQQ = r.FormValue("qq")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"code":0,"reason":"ok"}`))
	}))
	defer srv.Close()

	sender := NewSender()
	sender.qmsgURL = srv.URL

	err := sender.Send(context.Background(), config.NotifyConfig{
		QmsgKey:  "testkey123",
		QmsgMode: "group",
		QmsgQQ:   "123456789",
	}, "飞牛NAS", "RustDesk 中转", "BACKUP", "切换至群晖")
	if err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	if gotPath != "/group/testkey123" {
		t.Fatalf("unexpected Qmsg path: %s", gotPath)
	}
	if gotQQ != "123456789" {
		t.Fatalf("unexpected qq param: %s", gotQQ)
	}
	if !strings.Contains(gotMsg, "RustDesk 中转") {
		t.Fatalf("unexpected msg body: %s", gotMsg)
	}
}
