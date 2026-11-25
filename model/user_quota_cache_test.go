package model

import (
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdminQuotaCacheDeltaUsesCommittedUserQuota(t *testing.T) {
	for _, tc := range []struct {
		name                string
		quota, gift, cached int
		mode                string
		value, wantDelta    int
		pendingConsumption  int
	}{
		{name: "delayed consumption stays additive", quota: 50, gift: 50, cached: 100, mode: "add", value: 10, wantDelta: 10, pendingConsumption: 50},
		{name: "repair uses old mirror instead of source total", quota: 0, gift: 100, cached: 0, mode: "override", value: 25, wantDelta: 25},
	} {
		t.Run(tc.name, func(t *testing.T) {
			truncateTables(t)
			require.NoError(t, DB.Create(&User{
				Id:          1062,
				Username:    "mozia_wallet_user",
				Quota:       tc.quota,
				Status:      common.UserStatusEnabled,
				AuthVersion: 1,
			}).Error)
			require.NoError(t, DB.Create(&MoziaWalletBalance{UserId: 1062, Source: MoziaWalletSourceGift, Balance: tc.gift}).Error)

			server := miniredis.RunT(t)
			originalRDB, originalEnabled := common.RDB, common.RedisEnabled
			client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
			common.RDB, common.RedisEnabled = client, true
			t.Cleanup(func() {
				common.RDB, common.RedisEnabled = originalRDB, originalEnabled
				_ = client.Close()
			})

			_, err := GetUserCache(1062)
			require.NoError(t, err)
			cacheKey := getUserCacheKey(1062)
			server.HSet(cacheKey, "Quota", strconv.Itoa(tc.cached))

			adjustment, err := AdjustUserQuota(1062, common.RoleRootUser, tc.mode, tc.value)
			require.NoError(t, err)

			wantCached := tc.cached + tc.wantDelta
			assert.Equal(t, strconv.Itoa(wantCached), server.HGet(cacheKey, "Quota"))

			if tc.pendingConsumption > 0 {
				require.NoError(t, cacheDecrUserQuota(1062, int64(tc.pendingConsumption)))
				wantCached -= tc.pendingConsumption
			}
			assert.Equal(t, strconv.Itoa(wantCached), server.HGet(cacheKey, "Quota"))
			assert.Equal(t, adjustment.After, wantCached)
			assert.Equal(t, adjustment.After, getMoziaUserQuota(t, 1062))
		})
	}
}
