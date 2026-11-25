package doubao

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
)

type ContentItem struct {
	Type     string    `json:"type,omitempty"`
	Text     string    `json:"text,omitempty"`
	ImageURL *MediaURL `json:"image_url,omitempty"`
	VideoURL *MediaURL `json:"video_url,omitempty"`
	AudioURL *MediaURL `json:"audio_url,omitempty"`
	Role     string    `json:"role,omitempty"`
}

type MediaURL struct {
	URL string `json:"url,omitempty"`
}

type responsePayload struct {
	ID string `json:"id"`
}

type responseTask struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Status  string `json:"status"`
	Content struct {
		VideoURL string `json:"video_url"`
	} `json:"content"`
	Seed            int    `json:"seed"`
	Resolution      string `json:"resolution"`
	Duration        int    `json:"duration"`
	Ratio           string `json:"ratio"`
	FramesPerSecond int    `json:"framespersecond"`
	ServiceTier     string `json:"service_tier"`
	Tools           []struct {
		Type string `json:"type"`
	} `json:"tools"`
	Usage struct {
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
		ToolUsage        struct {
			WebSearch int `json:"web_search"`
		} `json:"tool_usage"`
	} `json:"usage"`
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	CreatedAt int64 `json:"created_at"`
	UpdatedAt int64 `json:"updated_at"`
}

// NativeTaskAdaptor preserves Ark JSON while using the existing task billing and polling lifecycle.
type NativeTaskAdaptor struct {
	taskcommon.BaseBilling
	ChannelType int
	apiKey      string
	baseURL     string
}

func (a *NativeTaskAdaptor) Init(info *relaycommon.RelayInfo) {
	if info == nil || info.ChannelMeta == nil {
		return
	}
	a.ChannelType = info.ChannelType
	a.baseURL = info.ChannelBaseUrl
	a.apiKey = info.ApiKey
}

func (a *NativeTaskAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	if !common.SupportsVolcengineVideo(info.ChannelType) {
		return service.TaskErrorWrapperLocal(fmt.Errorf("channel does not support native Volcengine video"), "unsupported_channel", http.StatusBadRequest)
	}
	var input struct {
		Model    string        `json:"model"`
		Content  []ContentItem `json:"content"`
		Duration *int          `json:"duration,omitempty"`
	}
	if err := common.UnmarshalBodyReusable(c, &input); err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	if strings.TrimSpace(input.Model) == "" || len(input.Content) == 0 {
		return service.TaskErrorWrapperLocal(fmt.Errorf("model and non-empty content are required"), "invalid_request", http.StatusBadRequest)
	}
	for _, item := range input.Content {
		if strings.TrimSpace(item.Type) == "" {
			return service.TaskErrorWrapperLocal(fmt.Errorf("content items must have a type"), "invalid_request", http.StatusBadRequest)
		}
	}
	info.Action = constant.TaskActionGenerate
	return nil
}

func (a *NativeTaskAdaptor) EstimateBilling(_ *gin.Context, _ *relaycommon.RelayInfo) map[string]float64 {
	return nil
}

func nativeTaskURL(baseURL string) string {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	baseURL = strings.TrimSuffix(baseURL, "/v1")
	baseURL = strings.TrimSuffix(baseURL, "/api/v3")
	return baseURL + constant.VolcengineVideoTaskPath
}

func (a *NativeTaskAdaptor) BuildRequestURL(_ *relaycommon.RelayInfo) (string, error) {
	return nativeTaskURL(a.baseURL), nil
}

func (a *NativeTaskAdaptor) BuildRequestHeader(_ *gin.Context, req *http.Request, _ *relaycommon.RelayInfo) error {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.apiKey)
	return nil
}

func (a *NativeTaskAdaptor) BuildRequestBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	var payload map[string]json.RawMessage
	if err := common.UnmarshalBodyReusable(c, &payload); err != nil {
		return nil, err
	}
	modelJSON, err := common.Marshal(info.UpstreamModelName)
	if err != nil {
		return nil, err
	}
	payload["model"] = modelJSON
	data, err := common.Marshal(payload)
	return bytes.NewReader(data), err
}

func (a *NativeTaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	return channel.DoTaskApiRequest(a, c, info, requestBody)
}

func (a *NativeTaskAdaptor) ParseResponse(_ *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*channel.TaskSubmitResponse, *dto.TaskError) {
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, service.TaskErrorWrapper(err, "read_response_failed", http.StatusBadGateway)
	}
	var submitted responsePayload
	if err := common.Unmarshal(body, &submitted); err != nil || strings.TrimSpace(submitted.ID) == "" {
		return nil, service.TaskErrorWrapper(fmt.Errorf("upstream did not return a task id"), "invalid_response", http.StatusBadGateway)
	}
	// Native callbacks and draft-task references use the same id as the upstream.
	info.PublicTaskID = submitted.ID
	return &channel.TaskSubmitResponse{
		UpstreamTaskID: submitted.ID,
		TaskData:       body,
		ClientResponse: json.RawMessage(body),
	}, nil
}

func (a *NativeTaskAdaptor) FetchTask(baseURL, key string, task *model.Task, proxy string) (*http.Response, error) {
	taskID := ""
	if task != nil {
		taskID = strings.TrimSpace(task.GetUpstreamTaskID())
	}
	if taskID == "" {
		return nil, fmt.Errorf("task_id is required")
	}
	queryAdaptor := *a
	queryAdaptor.baseURL, queryAdaptor.apiKey = baseURL, key
	return queryAdaptor.QueryTask(context.Background(), http.MethodGet, taskID, nil, proxy)
}

// QueryTask serves native get/list/delete with the credentials used at submission.
func (a *NativeTaskAdaptor) QueryTask(ctx context.Context, method, taskID string, query url.Values, proxy string) (*http.Response, error) {
	requestURL := nativeTaskURL(a.baseURL)
	if taskID != "" {
		requestURL += "/" + url.PathEscape(taskID)
	}
	if len(query) != 0 {
		requestURL += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, requestURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+a.apiKey)
	req.Header.Set("Accept", "application/json")
	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, err
	}
	return client.Do(req)
}

func (a *NativeTaskAdaptor) ParseTaskResult(_ *model.Task, _ *http.Response, respBody []byte) (*relaycommon.TaskInfo, error) {
	var resTask responseTask
	if err := common.Unmarshal(respBody, &resTask); err != nil {
		return nil, errors.Wrap(err, "unmarshal task result failed")
	}

	taskResult := relaycommon.TaskInfo{
		Code:   0,
		TaskID: resTask.ID,
	}

	switch resTask.Status {
	case "pending", "queued":
		taskResult.Status = model.TaskStatusQueued
		taskResult.Progress = "10%"
	case "processing", "running":
		taskResult.Status = model.TaskStatusInProgress
		taskResult.Progress = "50%"
	case "succeeded":
		taskResult.Status = model.TaskStatusSuccess
		taskResult.Progress = "100%"
		taskResult.Url = resTask.Content.VideoURL
		taskResult.CompletionTokens = resTask.Usage.CompletionTokens
		taskResult.TotalTokens = resTask.Usage.TotalTokens
		if taskResult.TotalTokens == 0 {
			taskResult.TotalTokens = taskResult.CompletionTokens
		}
	case "failed", "cancelled", "expired":
		taskResult.Status = model.TaskStatusFailure
		taskResult.Progress = "100%"
		taskResult.Reason = resTask.Error.Message
		if taskResult.Reason == "" {
			taskResult.Reason = "task " + resTask.Status
		}
	default:
		return nil, fmt.Errorf("unknown Volcengine task status: %q", resTask.Status)
	}

	return &taskResult, nil
}

func (a *NativeTaskAdaptor) ConvertToOpenAIVideo(originTask *model.Task) ([]byte, error) {
	var dResp responseTask
	if err := common.Unmarshal(originTask.Data, &dResp); err != nil {
		return nil, errors.Wrap(err, "unmarshal doubao task data failed")
	}

	openAIVideo := dto.NewOpenAIVideo()
	openAIVideo.ID = originTask.TaskID
	openAIVideo.TaskID = originTask.TaskID
	openAIVideo.Status = originTask.Status.ToVideoStatus()
	openAIVideo.SetProgressStr(originTask.Progress)
	openAIVideo.SetMetadata("url", dResp.Content.VideoURL)
	openAIVideo.CreatedAt = originTask.CreatedAt
	openAIVideo.CompletedAt = originTask.UpdatedAt
	openAIVideo.Model = originTask.Properties.OriginModelName

	if dResp.Status == "failed" {
		openAIVideo.Error = &dto.OpenAIVideoError{
			Message: dResp.Error.Message,
			Code:    dResp.Error.Code,
		}
	}

	return common.Marshal(openAIVideo)
}

func (a *NativeTaskAdaptor) GetModelList() []string {
	return []string{
		"doubao-seedance-1-0-pro-250528",
		"doubao-seedance-1-0-lite-t2v-250428",
		"doubao-seedance-1-0-lite-i2v-250428",
	}
}

func (a *NativeTaskAdaptor) GetChannelName() string {
	return string(constant.TaskPlatformVolcengineVideo)
}
