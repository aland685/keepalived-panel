package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/aland685/keepalived-panel/internal/config"
)

// Sender dispatches state-change notifications to Qmsg and/or a custom webhook.
type Sender struct {
	client  *http.Client
	qmsgURL string // override for testing; defaults to https://qmsg.zendee.cn
}

// NewSender creates a notification sender.
func NewSender() *Sender {
	return &Sender{
		client: &http.Client{Timeout: 8 * time.Second},
	}
}

// Send dispatches a notification message based on NotifyConfig.
func (s *Sender) Send(ctx context.Context, cfg config.NotifyConfig, nodeName, instanceName, state, detail string) error {
	var errs []string
	msg := fmt.Sprintf("【Keepalived 高可用通知】\n节点：%s\n业务：%s\n状态：%s\n详情：%s\n时间：%s",
		nodeName, instanceName, state, detail, time.Now().Format("2006-01-02 15:04:05"))

	if strings.TrimSpace(cfg.QmsgKey) != "" {
		if err := s.sendQmsg(ctx, cfg, msg); err != nil {
			errs = append(errs, "Qmsg: "+err.Error())
		}
	}

	if strings.TrimSpace(cfg.WebhookURL) != "" {
		if err := s.sendWebhook(ctx, cfg.WebhookURL, nodeName, instanceName, state, detail, msg); err != nil {
			errs = append(errs, "Webhook: "+err.Error())
		}
	}

	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

func (s *Sender) sendQmsg(ctx context.Context, cfg config.NotifyConfig, msg string) error {
	base := s.qmsgURL
	if base == "" {
		base = "https://qmsg.zendee.cn"
	}
	mode := "send"
	if cfg.QmsgMode == "group" {
		mode = "group"
	}
	endpoint := fmt.Sprintf("%s/%s/%s", strings.TrimRight(base, "/"), mode, url.PathEscape(cfg.QmsgKey))

	form := url.Values{}
	form.Set("msg", msg)
	if strings.TrimSpace(cfg.QmsgQQ) != "" {
		form.Set("qq", strings.TrimSpace(cfg.QmsgQQ))
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed struct {
		Success bool   `json:"success"`
		Reason  string `json:"reason"`
	}
	if err := json.Unmarshal(body, &parsed); err == nil && !parsed.Success && parsed.Reason != "" {
		return errors.New(parsed.Reason)
	}
	return nil
}

func (s *Sender) sendWebhook(ctx context.Context, webhookURL, nodeName, instanceName, state, detail, text string) error {
	payload := map[string]any{
		"node":      nodeName,
		"instance":  instanceName,
		"state":     state,
		"detail":    detail,
		"text":      text,
		"timestamp": time.Now().Format(time.RFC3339),
	}
	data, _ := json.Marshal(payload)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}
