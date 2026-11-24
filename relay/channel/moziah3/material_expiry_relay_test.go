package moziah3_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRelayTaskSubmitRejectsExpiredPlatformMaterialBeforeBillingAndUpstream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	uploadedAt := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	now := uploadedAt
	storage := &service.MaterialObjectStorage{
		Endpoint:         "http://117.161.30.178:30333",
		InternalEndpoint: "http://172.16.10.151:30333",
		Bucket:           "h3-inputs",
		Region:           "us-east-1",
		AccessKeyID:      "ak",
		AccessKeySecret:  "sk",
		Now:              func() time.Time { return now },
	}
	service.SetMaterialObjectStorage(storage)
	t.Cleanup(func() { service.SetMaterialObjectStorage(nil) })

	publicURL, err := storage.PublicURL("materials/2026/09/20/abc.png")
	require.NoError(t, err)

	db, err := gorm.Open(sqlite.Open("file::memory:?cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	origDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = origDB })
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.Token{},
		&model.Option{},
		&model.MoziaWalletBalance{},
		&model.MoziaWalletTransaction{},
		&model.MoziaWalletReservation{},
		&model.MoziaModelQuotaPolicy{},
	))

	origRatios := ratio_setting.ModelRatio2JSONString()
	origPrices := ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() {
		_ = ratio_setting.UpdateModelRatioByJSONString(origRatios)
		_ = ratio_setting.UpdateModelPriceByJSONString(origPrices)
	})
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"minimax/minimax-h3-ref2va":1,"minimax/minimax-h3-vdn":1}`))

	require.NoError(t, db.Create(&model.User{Id: 801, Username: "q23-user", Group: "default", Status: common.UserStatusEnabled, Quota: 500_000}).Error)
	require.NoError(t, db.Create(&model.Token{Id: 8001, UserId: 801, Key: "sk-q23-funded", Name: "pack", Status: common.TokenStatusEnabled, RemainQuota: 500_000, SelfFunded: true}).Error)
	require.NoError(t, db.Create(&model.Token{Id: 8002, UserId: 801, Key: "sk-q23-wallet", Name: "wallet", Status: common.TokenStatusEnabled, UnlimitedQuota: true, SelfFunded: false}).Error)

	var upstreamHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"should-not-be-created"}`))
	}))
	defer upstream.Close()

	// 第 8 天：原公网链接已过 7 天有效期
	now = uploadedAt.Add(8 * 24 * time.Hour)

	cases := []struct {
		name        string
		channelType int
		modelName   string
		tokenId     int
		tokenKey    string
		selfFunded  bool
		body        string
	}{
		{
			name:        "H3 JSON expired reference image with self-funded token",
			channelType: constant.ChannelTypeMoziaH3,
			modelName:   "minimax/minimax-h3-ref2va",
			tokenId:     8001,
			tokenKey:    "sk-q23-funded",
			selfFunded:  true,
			body: `{
				"model":"minimax/minimax-h3-ref2va",
				"prompt":"walk <Picture 1>",
				"duration":5,
				"size":"1344x768",
				"content":[{"type":"image_url","role":"reference_image","image_url":{"url":"` + publicURL + `"}}]
			}`,
		},
		{
			name:        "H3 VDN expired first frame URL with wallet token",
			channelType: constant.ChannelTypeMoziaH3VDN,
			modelName:   "minimax/minimax-h3-vdn",
			tokenId:     8002,
			tokenKey:    "sk-q23-wallet",
			selfFunded:  false,
			body: `{
				"model":"minimax/minimax-h3-vdn",
				"prompt":"walk forward",
				"first_frame":"` + publicURL + `"
			}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewBufferString(tc.body))
			ctx.Request.Header.Set("Content-Type", "application/json")
			bodyStorage, err := common.GetBodyStorage(ctx)
			require.NoError(t, err)
			defer func() { _ = bodyStorage.Close() }()

			common.SetContextKey(ctx, constant.ContextKeyChannelType, tc.channelType)
			common.SetContextKey(ctx, constant.ContextKeyChannelId, 101)
			common.SetContextKey(ctx, constant.ContextKeyChannelBaseUrl, upstream.URL)
			common.SetContextKey(ctx, constant.ContextKeyChannelKey, "secret")
			common.SetContextKey(ctx, constant.ContextKeyOriginalModel, tc.modelName)
			info := &relaycommon.RelayInfo{
				UserId:          801,
				UserGroup:       "default",
				UsingGroup:      "default",
				TokenId:         tc.tokenId,
				TokenKey:        tc.tokenKey,
				TokenUnlimited:  !tc.selfFunded,
				TokenSelfFunded: tc.selfFunded,
				RequestId:       "req-q23-" + tc.name,
				OriginModelName: tc.modelName,
				TaskRelayInfo:   &relaycommon.TaskRelayInfo{},
			}

			res, taskErr := relay.RelayTaskSubmit(ctx, info)
			require.Nil(t, res)
			require.NotNil(t, taskErr)
			assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
			assert.Equal(t, "material_url_expired", taskErr.Code)
			assert.True(t, taskErr.LocalError)
			assert.Contains(t, taskErr.Message, "已过期")
			assert.Zero(t, upstreamHits.Load(), "过期素材不得向上游创建任务")

			var user model.User
			require.NoError(t, db.First(&user, 801).Error)
			assert.Equal(t, 500_000, user.Quota, "钱包余额不得变动")
			var token model.Token
			require.NoError(t, db.First(&token, 8001).Error)
			assert.Equal(t, 500_000, token.RemainQuota, "自带资金 Key 余额不得变动")
			var reservations int64
			require.NoError(t, db.Model(&model.MoziaWalletReservation{}).Count(&reservations).Error)
			assert.Zero(t, reservations, "不得产生钱包预留记录")
		})
	}
}
