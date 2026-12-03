package constant

// Mozia 私有渠道扩展。
//
// 这些渠道是 mozia 分支自有的，不在 upstream new-api 中存在。为减少未来与
// upstream 合并的冲突：
//   - ID 固定在 200+ 高位段，留足空间给 upstream 增加新渠道，不撞号。
//   - 渠道名、base URL 通过本文件 init() 注入到 upstream 的 ChannelTypeNames
//     map 与 ChannelBaseURLs slice，不修改 upstream 文件本身。
const (
	ChannelTypeMoziaSeedanceVideos = 204 // Seedance 兼容异步视频渠道（/v1/videos）
	ChannelTypeMoziaArtsapi        = 206 // ArtsAPI 兼容异步视频渠道
	ChannelTypeMoziaH3             = 207 // MiniMax H3 SGLang Diffusion 异步视频
	ChannelTypeMoziaH3VDN          = 208 // MiniMax H3 VDN multipart 异步视频
)

var moziaChannelTypeNames = map[int]string{
	ChannelTypeMoziaSeedanceVideos: "SeedanceCompatible-Videos",
	ChannelTypeMoziaArtsapi:        "Artsapi",
	ChannelTypeMoziaH3:             "MoziaH3",
	ChannelTypeMoziaH3VDN:          "MoziaH3-VDN",
}

var moziaChannelBaseURLs = map[int]string{
	ChannelTypeMoziaSeedanceVideos: "",
	ChannelTypeMoziaArtsapi:        "https://ai.artsapi.com",
	ChannelTypeMoziaH3:             "",
	ChannelTypeMoziaH3VDN:          "",
}

func init() {
	maxID := 0
	for id := range moziaChannelBaseURLs {
		if id > maxID {
			maxID = id
		}
	}
	for len(ChannelBaseURLs) <= maxID {
		ChannelBaseURLs = append(ChannelBaseURLs, "")
	}
	for id, url := range moziaChannelBaseURLs {
		ChannelBaseURLs[id] = url
	}
	for id, name := range moziaChannelTypeNames {
		ChannelTypeNames[id] = name
	}
}

func IsMoziaVideoTaskChannel(channelType int) bool {
	switch channelType {
	case ChannelTypeMoziaSeedanceVideos,
		ChannelTypeMoziaArtsapi,
		ChannelTypeMoziaH3,
		ChannelTypeMoziaH3VDN:
		return true
	default:
		return false
	}
}
