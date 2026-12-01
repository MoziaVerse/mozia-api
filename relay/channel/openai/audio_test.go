package openai

import (
	"bytes"
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func buildTestWAV(sampleRate uint32, seconds uint32) []byte {
	const channels = uint16(1)
	const bitsPerSample = uint16(16)
	bytesPerSample := uint32(bitsPerSample / 8)
	dataSize := sampleRate * uint32(channels) * bytesPerSample * seconds

	buf := bytes.NewBuffer(make([]byte, 0, 44+dataSize))
	buf.WriteString("RIFF")
	_ = binary.Write(buf, binary.LittleEndian, uint32(36+dataSize))
	buf.WriteString("WAVE")
	buf.WriteString("fmt ")
	_ = binary.Write(buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(buf, binary.LittleEndian, channels)
	_ = binary.Write(buf, binary.LittleEndian, sampleRate)
	_ = binary.Write(buf, binary.LittleEndian, sampleRate*uint32(channels)*bytesPerSample)
	_ = binary.Write(buf, binary.LittleEndian, channels*uint16(bytesPerSample))
	_ = binary.Write(buf, binary.LittleEndian, bitsPerSample)
	buf.WriteString("data")
	_ = binary.Write(buf, binary.LittleEndian, dataSize)
	buf.Write(make([]byte, dataSize))
	return buf.Bytes()
}

func TestOpenaiTTSHandlerSetsContentLengthAndParsesWAVDurationFromContentType(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", nil)

	wavPayload := buildTestWAV(48000, 6)
	upstream := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"audio/wav"}},
		Body:       io.NopCloser(bytes.NewReader(wavPayload)),
	}

	info := &relaycommon.RelayInfo{
		// Omit ResponseFormat (or pass "pcm" fallback) to verify Content-Type: audio/wav wins.
		Request: &dto.AudioRequest{Model: "matrix-tts-v1", Input: "hello"},
	}
	info.SetEstimatePromptTokens(5)

	usage := OpenaiTTSHandler(c, upstream, info)
	require.NotNil(t, usage)
	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, "audio/wav", recorder.Header().Get("Content-Type"))
	assert.Equal(t, strconv.Itoa(len(wavPayload)), recorder.Header().Get("Content-Length"))
	assert.Equal(t, wavPayload, recorder.Body.Bytes())
	// 6s audio -> ceil(6)/60 * 1000 = 100 audio completion tokens (not 576KB size fallback!).
	assert.Equal(t, 100, usage.CompletionTokens)
	assert.Equal(t, 100, usage.CompletionTokenDetails.AudioTokens)
	assert.Equal(t, 105, usage.TotalTokens)
}
