package middleware

import (
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/metrics"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// ObservePaymentWebhook records payment callback success/rejection/error rates
// by provider without interfering with provider-specific verification handlers.
func ObservePaymentWebhook(provider string) gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if r := recover(); r != nil {
				metrics.RecordPaymentWebhook(provider, "error")
				panic(r)
			}
			code := c.Writer.Status()
			switch {
			case code >= 200 && code < 300:
				metrics.RecordPaymentWebhook(provider, "success")
			case code >= 400 && code < 500:
				metrics.RecordPaymentWebhook(provider, "rejected")
			default:
				metrics.RecordPaymentWebhook(provider, "error")
			}
		}()
		c.Next()
	}
}

// ObserveRelayOutcome records final synchronous text-generation outcomes into
// Prometheus metrics without writing analytics rows to the database.
func ObserveRelayOutcome() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method != http.MethodPost || !isMetricsRelayOutcomePath(c.Request.URL.Path) {
			c.Next()
			return
		}
		started := time.Now()
		defer func() {
			panicValue := recover()
			recordRelayRequestOutcome(c, started, panicValue != nil)
			if panicValue != nil {
				panic(panicValue)
			}
		}()
		c.Next()
	}
}

func isMetricsRelayOutcomePath(path string) bool {
	path, _, _ = strings.Cut(path, "?")
	switch path {
	case "/v1/chat/completions", "/v1/completions", "/v1/messages", "/v1/responses", "/v1/responses/compact", "/v1beta/openai/chat/completions", "/pg/chat/completions":
		return true
	}
	return (strings.HasPrefix(path, "/v1beta/models/") || strings.HasPrefix(path, "/v1/models/")) &&
		(strings.HasSuffix(path, ":generateContent") || strings.HasSuffix(path, ":streamGenerateContent"))
}

func recordRelayRequestOutcome(c *gin.Context, started time.Time, panicked bool) {
	statusCode := c.Writer.Status()
	outcome := "unknown"
	errorCode := c.GetString("metrics_error_code")
	streamStatus := c.GetString("metrics_stream_status")
	switch {
	case panicked:
		outcome, statusCode = "error", http.StatusInternalServerError
	case c.GetString("metrics_stream_end") == "client_gone":
		outcome = "cancelled"
	case errorCode != "" || c.GetInt("metrics_error_status") >= 400 || streamStatus == "error" || statusCode >= 400:
		outcome = "error"
	case c.GetBool("metrics_consumed") && statusCode >= 200 && statusCode < 300 && (!c.GetBool("metrics_stream") || streamStatus == "ok"):
		outcome = "success"
	case c.Request.Context().Err() != nil:
		outcome = "cancelled"
	}

	requested := common.GetContextKeyString(c, constant.ContextKeyOriginalModel)
	if requested == "" && strings.Contains(c.Request.URL.Path, "/models/") {
		_, name, _ := strings.Cut(c.Request.URL.Path, "/models/")
		requested, _, _ = strings.Cut(name, ":")
	}
	if requested == "" {
		if value, ok := c.Get(common.KeyBodyStorage); ok {
			if storage, ok := value.(common.BodyStorage); ok && storage.Size() <= 64*1024 {
				if body, err := storage.Bytes(); err == nil {
					requested = gjson.GetBytes(body, "model").String()
				}
			}
		}
	}

	groupName := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	if groupName == "" {
		groupName = c.GetString("group")
	}

	metrics.RecordRequestOutcome(metrics.RequestOutcomeSample{
		Model:      requested,
		Group:      groupName,
		UserID:     c.GetInt("id"),
		Username:   c.GetString("username"),
		Outcome:    outcome,
		ErrorClass: classifyRelayOutcomeError(c, outcome, statusCode, streamStatus, panicked),
		StatusCode: statusCode,
		IsStream:   c.GetBool("metrics_stream"),
		Duration:   time.Since(started),
	})
}

func classifyRelayOutcomeError(c *gin.Context, outcome string, statusCode int, streamStatus string, panicked bool) string {
	switch {
	case panicked:
		return "panic"
	case outcome == "cancelled":
		return "client_cancelled"
	case outcome == "success":
		return "none"
	case streamStatus == "error":
		return "stream_error"
	}
	if explicit := c.GetString("metrics_error_class"); explicit != "" {
		return explicit
	}
	errStatus := c.GetInt("metrics_error_status")
	if errStatus == 0 {
		errStatus = statusCode
	}
	if errStatus >= 400 && errStatus < 500 {
		return "client_4xx"
	}
	return "gateway_5xx"
}
