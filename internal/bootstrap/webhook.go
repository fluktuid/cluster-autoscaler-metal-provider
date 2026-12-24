package bootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/rs/zerolog/log"
)

// WebhookConfig holds the configuration for webhook-based lifecycle management.
type WebhookConfig struct {
	// JoinURL is called when a node needs to join a cluster.
	JoinURL string
	// ResetURL is called when a node needs to leave a cluster.
	ResetURL string
	// Headers are additional HTTP headers to send with requests.
	Headers map[string]string
	// Timeout for HTTP requests. Defaults to 5 minutes.
	Timeout time.Duration
}

// WebhookRequest is the JSON body sent to bootstrap/reset webhooks.
type WebhookRequest struct {
	ClusterName string `json:"clusterName"`
	DeviceName  string `json:"deviceName"`
}

// Webhook implements NodeLifecycleManager using HTTP webhooks.
type Webhook struct {
	config WebhookConfig
	client *http.Client
}

// NewWebhook creates a new webhook-based lifecycle manager.
func NewWebhook(cfg WebhookConfig) *Webhook {
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = 5 * time.Minute
	}
	return &Webhook{
		config: cfg,
		client: &http.Client{Timeout: timeout},
	}
}

func (w *Webhook) Bootstrap(ctx context.Context, clusterName, deviceName string) error {
	if w.config.JoinURL == "" {
		log.Debug().Str("cluster", clusterName).Str("device", deviceName).Msg("no join webhook configured, skipping bootstrap")
		return nil
	}
	log.Info().Str("cluster", clusterName).Str("device", deviceName).Str("url", w.config.JoinURL).Msg("calling bootstrap webhook")
	return w.callWebhook(ctx, w.config.JoinURL, clusterName, deviceName)
}

func (w *Webhook) Reset(ctx context.Context, clusterName, deviceName string) error {
	if w.config.ResetURL == "" {
		log.Debug().Str("cluster", clusterName).Str("device", deviceName).Msg("no reset webhook configured, skipping reset")
		return nil
	}
	log.Info().Str("cluster", clusterName).Str("device", deviceName).Str("url", w.config.ResetURL).Msg("calling reset webhook")
	return w.callWebhook(ctx, w.config.ResetURL, clusterName, deviceName)
}

func (w *Webhook) callWebhook(ctx context.Context, url, clusterName, deviceName string) error {
	body := WebhookRequest{
		ClusterName: clusterName,
		DeviceName:  deviceName,
	}
	data, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("marshal webhook request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("create webhook request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range w.config.Headers {
		req.Header.Set(k, v)
	}

	resp, err := w.client.Do(req)
	if err != nil {
		return fmt.Errorf("webhook request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webhook returned status %d", resp.StatusCode)
	}

	log.Info().Str("cluster", clusterName).Str("device", deviceName).Int("status", resp.StatusCode).Msg("webhook completed successfully")
	return nil
}
