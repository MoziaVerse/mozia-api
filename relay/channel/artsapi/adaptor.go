package artsapi

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/seedance"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const channelName = "artsapi"

// TaskAdaptor keeps ArtsAPI-specific request and response behavior isolated
// while reusing the compatible /v1/video/generations task lifecycle.
type TaskAdaptor struct {
	seedance.TaskAdaptor
}

type taskRequest struct {
	Prompt   string                        `json:"prompt"`
	Model    string                        `json:"model,omitempty"`
	Duration *int                          `json:"duration,omitempty"`
	Size     string                        `json:"size,omitempty"`
	Content  []relaycommon.TaskContentItem `json:"content,omitempty"`
}

type taskUsageResponse struct {
	Usage struct {
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage"`
}

func (a *TaskAdaptor) GetChannelName() string {
	return channelName
}

// EstimateBilling keeps the unconfigured model default at one ModelPrice per
// task. Explicit task billing rules can still opt the model into per-second or
// parametric billing.
func (a *TaskAdaptor) EstimateBilling(_ *gin.Context, _ *relaycommon.RelayInfo) map[string]float64 {
	return nil
}

func (a *TaskAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	if strings.TrimSpace(info.ChannelBaseUrl) == "" {
		return service.TaskErrorWrapperLocal(fmt.Errorf("channel base URL is required"), "invalid_channel_base_url", http.StatusBadRequest)
	}

	var input taskRequest
	if err := common.UnmarshalBodyReusable(c, &input); err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	req := relaycommon.TaskSubmitReq{
		Prompt:  input.Prompt,
		Model:   input.Model,
		Size:    input.Size,
		Content: input.Content,
	}
	summary, err := req.ParseVideoContent()
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	if summary.Prompt == "" {
		return service.TaskErrorWrapperLocal(fmt.Errorf("prompt is required"), "invalid_request", http.StatusBadRequest)
	}
	req.Prompt = summary.Prompt

	if input.Duration == nil || *input.Duration <= 0 {
		return service.TaskErrorWrapperLocal(
			fmt.Errorf("duration is required and must be a positive number of seconds"),
			"invalid_duration",
			http.StatusBadRequest,
		)
	}

	req.Duration = *input.Duration

	info.Action = "generate"
	c.Set("task_request", req)
	return nil
}

func (a *TaskAdaptor) BuildRequestBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	req, err := relaycommon.GetTaskRequest(c)
	if err != nil {
		return nil, err
	}
	body, err := a.TaskAdaptor.BuildRequestBody(c, info)
	if err != nil || len(req.Content) == 0 {
		return body, err
	}

	var payload map[string]any
	if err := common.DecodeJson(body, &payload); err != nil {
		return nil, err
	}
	// ArtsAPI forwards native content as a whole; keep the effective prompt in
	// that array instead of mixing it with the simplified prompt/images form.
	content := []relaycommon.TaskContentItem{{Type: "text", Text: req.Prompt}}
	for _, item := range req.Content {
		if strings.TrimSpace(item.Type) != "text" {
			content = append(content, item)
		}
	}
	payload["content"] = content
	for _, key := range []string{"prompt", "image", "images", "image_urls", "videos", "audios"} {
		delete(payload, key)
	}
	data, err := common.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return bytes.NewReader(data), nil
}

func (a *TaskAdaptor) ParseTaskResult(task *model.Task, resp *http.Response, respBody []byte) (*relaycommon.TaskInfo, error) {
	result, err := a.TaskAdaptor.ParseTaskResult(task, resp, respBody)
	if err != nil {
		return nil, err
	}

	var response taskUsageResponse
	if err := common.Unmarshal(respBody, &response); err != nil {
		return nil, fmt.Errorf("decode ArtsAPI task usage: %w", err)
	}
	result.CompletionTokens = response.Usage.CompletionTokens
	result.TotalTokens = response.Usage.TotalTokens
	if result.TotalTokens == 0 {
		result.TotalTokens = result.CompletionTokens
	}
	return result, nil
}
