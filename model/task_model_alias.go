package model

import (
	"cmp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
)

// TaskAliasTarget is one mapping-derived alias after cross-channel aggregation.
// Declared is empty when the same plugin resolves the alias to more than one
// declared tail (display-only; pin is disabled).
type TaskAliasTarget struct {
	Alias     string
	Declared  string
	PluginKey string
}

type taskAliasView struct {
	generation    uint64
	expiresAt     time.Time
	byFold        map[string]TaskAliasTarget
	targetsByFold map[string][]TaskAliasTarget
}

const taskAliasViewTTL = 60 * time.Second

var (
	taskAliasViewPtr   atomic.Pointer[taskAliasView]
	taskAliasRebuildMu sync.Mutex
)

// ResolveTaskModelAlias returns the mapping-derived alias target for name
// (exact or ASCII-folded). g is the caller's routing generation: a Number
// mismatch or TTL expiry rebuilds the view against that generation.
func ResolveTaskModelAlias(g *jsplugin.RoutingGeneration, name string) (TaskAliasTarget, bool) {
	if g == nil || name == "" {
		return TaskAliasTarget{}, false
	}
	view := loadFreshTaskAliasView(g)
	if view == nil {
		return TaskAliasTarget{}, false
	}
	target, ok := view.byFold[jsplugin.ASCIIFold(name)]
	return target, ok
}

// ResolveTaskModelAliasTargets returns all per-plugin alias targets derived from
// enabled channels for name, ordered by ascending PluginKey. This includes
// secondary plugin channels that expose or map a model name declared by a
// different plugin.
func ResolveTaskModelAliasTargets(g *jsplugin.RoutingGeneration, name string) []TaskAliasTarget {
	if g == nil || name == "" {
		return nil
	}
	view := loadFreshTaskAliasView(g)
	if view == nil {
		return nil
	}
	return view.targetsByFold[jsplugin.ASCIIFold(name)]
}

// ResolveTaskModelAliasForPlugin returns the alias target for name bound to a
// specific plugin key, if any enabled channel provides it.
func ResolveTaskModelAliasForPlugin(g *jsplugin.RoutingGeneration, name, pluginKey string) (TaskAliasTarget, bool) {
	for _, target := range ResolveTaskModelAliasTargets(g, name) {
		if target.PluginKey == pluginKey {
			return target, true
		}
	}
	return TaskAliasTarget{}, false
}

// ResolveTaskPluginModel matches a client model name against a plugin's
// declared models as the host protocols do: a case variant is served under
// the declared spelling, a channel alias under the alias. declared is the
// model of models the name stands for. A nil g matches exact names only.
func ResolveTaskPluginModel(g *jsplugin.RoutingGeneration, name string, models []string) (served, declared string, ok bool) {
	if slices.Contains(models, name) {
		return name, name, true
	}
	canonical, hasCanonical := g.CanonicalModel(name)
	if hasCanonical && slices.Contains(models, canonical) {
		return canonical, canonical, true
	}
	for _, target := range ResolveTaskModelAliasTargets(g, name) {
		if target.Declared == "" || !slices.Contains(models, target.Declared) {
			continue
		}
		if hasCanonical {
			return canonical, target.Declared, true
		}
		return target.Alias, target.Declared, true
	}
	return "", "", false
}

func loadFreshTaskAliasView(g *jsplugin.RoutingGeneration) *taskAliasView {
	view := taskAliasViewPtr.Load()
	if taskAliasViewFresh(view, g.Number) {
		return view
	}
	taskAliasRebuildMu.Lock()
	defer taskAliasRebuildMu.Unlock()
	view = taskAliasViewPtr.Load()
	if taskAliasViewFresh(view, g.Number) {
		return view
	}
	rebuilt := buildTaskAliasView(g)
	taskAliasViewPtr.Store(rebuilt)
	return rebuilt
}

func taskAliasViewFresh(view *taskAliasView, generation uint64) bool {
	return view != nil && view.generation == generation && time.Now().Before(view.expiresAt)
}

func rebuildTaskAliasView() {
	taskAliasRebuildMu.Lock()
	defer taskAliasRebuildMu.Unlock()
	taskAliasViewPtr.Store(buildTaskAliasView(jsplugin.DefaultRegistry.Generation()))
}

func InvalidateTaskAliasView() {
	taskAliasViewPtr.Store(nil)
}

type taskAliasDraft struct {
	spellings []string
	byPlugin  map[string]map[string]struct{}
}

func buildTaskAliasView(generation *jsplugin.RoutingGeneration) *taskAliasView {
	genNum := uint64(0)
	if generation != nil {
		genNum = generation.Number
	}
	view := &taskAliasView{
		generation:    genNum,
		expiresAt:     time.Now().Add(taskAliasViewTTL),
		byFold:        make(map[string]TaskAliasTarget),
		targetsByFold: make(map[string][]TaskAliasTarget),
	}
	if DB == nil || generation == nil {
		return view
	}

	var channels []Channel
	err := DB.Select("id", "type", "models", "model_mapping", "setting").
		Where("status = ?", common.ChannelStatusEnabled).
		Find(&channels).Error
	if err != nil {
		common.SysError(common.LogText("rebuild task alias view: %s", err.Error()))
		return view
	}

	drafts := make(map[string]*taskAliasDraft)
	for i := range channels {
		channel := &channels[i]
		exposedList := channel.GetModels()
		inModels := make(map[string]struct{}, len(exposedList))
		for _, modelName := range exposedList {
			inModels[modelName] = struct{}{}
		}
		var modelMap map[string]string
		mappingJSON := channel.GetModelMapping()
		if mappingJSON != "" && mappingJSON != "{}" {
			parsedMap := make(map[string]string)
			if err := common.UnmarshalJsonStr(mappingJSON, &parsedMap); err != nil {
				common.SysError(common.LogText("task alias view: channel %d model_mapping: %s", channel.Id, err.Error()))
				continue
			}
			modelMap = parsedMap
		}
		// Dedicated task channels (Seedance 204, Artsapi 206, MoziaH3 207/208, or
		// task-plugin channels bound to Mozia plugins) allow operators to expose
		// arbitrary model IDs in channel.Models without hardcoding every endpoint
		// name in plugin.js, and must not misattribute vendor mapped names (such as
		// "MiniMax-H3" on an ArtsAPI channel) to unrelated vendor plugins.
		dedicatedKey := ""
		switch channel.Type {
		case constant.ChannelTypeMoziaSeedanceVideos:
			dedicatedKey = "seedance"
		case constant.ChannelTypeMoziaArtsapi:
			dedicatedKey = "artsapi"
		case constant.ChannelTypeMoziaH3, constant.ChannelTypeMoziaH3VDN:
			dedicatedKey = "moziah3"
		case constant.ChannelTypeTaskPlugin:
			setting := channel.GetSetting()
			for _, candidateKey := range []string{"seedance", "artsapi", "moziah3", "qwen-image"} {
				if !setting.BindsTaskPlugin(candidateKey) {
					continue
				}
				if dedicatedKey != "" {
					dedicatedKey = ""
					break
				}
				dedicatedKey = candidateKey
			}
		}

		if dedicatedKey == "" {
			boundTaskPluginKey := ""
			if channel.Type == constant.ChannelTypeTaskPlugin {
				boundTaskPluginKey = strings.TrimSpace(channel.GetSetting().TaskPluginKey)
			}
			for alias, mapped := range modelMap {
				if mapped == "" {
					continue
				}
				if _, exposed := inModels[alias]; !exposed {
					continue
				}
				canonicalAlias, aliasDeclared := generation.CanonicalModel(alias)
				tail, cyclic := followChannelModelMapping(modelMap, alias)
				if cyclic {
					common.SysError(common.LogText("task alias mapping cycle dropped: channel=%d key=%q", channel.Id, alias))
					continue
				}
				declared, ok := generation.CanonicalModel(tail)
				if !ok {
					continue
				}
				owners := generation.PluginsByModel(declared)
				if len(owners) == 0 {
					continue
				}
				for _, plugin := range owners {
					if boundTaskPluginKey != "" && plugin.Meta.Key != boundTaskPluginKey {
						continue
					}
					if aliasDeclared && slices.Contains(plugin.Meta.Models, canonicalAlias) {
						continue
					}
					fold := jsplugin.ASCIIFold(alias)
					draft := drafts[fold]
					if draft == nil {
						draft = &taskAliasDraft{byPlugin: make(map[string]map[string]struct{})}
						drafts[fold] = draft
					}
					draft.spellings = append(draft.spellings, alias)
					declareds := draft.byPlugin[plugin.Meta.Key]
					if declareds == nil {
						declareds = make(map[string]struct{})
						draft.byPlugin[plugin.Meta.Key] = declareds
					}
					declareds[declared] = struct{}{}
					if boundTaskPluginKey == "" {
						// Preserve legacy unpinned channel behavior: attribute to
						// the first plugin declaring the tail model, while shared
						// models expand through slices.Contains(models, declared).
						break
					}
				}
			}
			continue
		}
		plugin, ok := generation.Get(dedicatedKey)
		if !ok || len(plugin.Meta.Models) == 0 {
			continue
		}
		for _, exposed := range exposedList {
			exposed = strings.TrimSpace(exposed)
			if exposed == "" {
				continue
			}
			if canonicalExposed, alreadyDeclared := generation.CanonicalModel(exposed); alreadyDeclared && slices.Contains(plugin.Meta.Models, canonicalExposed) {
				continue
			}
			fold := jsplugin.ASCIIFold(exposed)
			declared := plugin.Meta.Models[0]
			tail := exposed
			if len(modelMap) > 0 {
				if mappedTail, cyclic := followChannelModelMapping(modelMap, exposed); !cyclic && mappedTail != "" {
					tail = mappedTail
					if canon, found := generation.CanonicalModel(mappedTail); found && slices.Contains(plugin.Meta.Models, canon) {
						declared = canon
					}
				}
			}
			if dedicatedKey == "moziah3" {
				lowerHint := strings.ToLower(exposed + " " + tail)
				switch {
				case strings.Contains(lowerHint, "vdn") && slices.Contains(plugin.Meta.Models, "minimax/minimax-h3-fl2va-vdn"):
					declared = "minimax/minimax-h3-fl2va-vdn"
				case strings.Contains(lowerHint, "ref2va") && slices.Contains(plugin.Meta.Models, "minimax/minimax-h3-ref2va"):
					declared = "minimax/minimax-h3-ref2va"
				case strings.Contains(lowerHint, "fl2va") && slices.Contains(plugin.Meta.Models, "minimax/minimax-h3-fl2va"):
					declared = "minimax/minimax-h3-fl2va"
				}
			}
			draft := drafts[fold]
			if draft == nil {
				draft = &taskAliasDraft{byPlugin: make(map[string]map[string]struct{})}
				drafts[fold] = draft
			}
			draft.spellings = append(draft.spellings, exposed)
			declareds := draft.byPlugin[plugin.Meta.Key]
			if declareds == nil {
				declareds = make(map[string]struct{})
				draft.byPlugin[plugin.Meta.Key] = declareds
			}
			declareds[declared] = struct{}{}
		}
	}

	for fold, draft := range drafts {
		alias := draft.spellings[0]
		for _, spelling := range draft.spellings[1:] {
			if spelling < alias {
				alias = spelling
			}
		}
		targets := make([]TaskAliasTarget, 0, len(draft.byPlugin))
		for key, declareds := range draft.byPlugin {
			declared := ""
			if len(declareds) == 1 {
				for name := range declareds {
					declared = name
				}
			}
			targets = append(targets, TaskAliasTarget{
				Alias:     alias,
				Declared:  declared,
				PluginKey: key,
			})
		}
		slices.SortFunc(targets, func(a, b TaskAliasTarget) int {
			return cmp.Compare(a.PluginKey, b.PluginKey)
		})
		view.targetsByFold[fold] = targets
		if _, alreadyDeclared := generation.CanonicalModel(alias); !alreadyDeclared && len(targets) > 0 {
			chosen := targets[0]
			for _, candidate := range targets {
				if candidate.Declared != "" {
					chosen = candidate
					break
				}
			}
			view.byFold[fold] = chosen
		}
	}
	return view
}

// followChannelModelMapping walks one channel's mapping the same way
// ModelMappedHelper does: visited-set cycle detection, self-map stops at
// the current hop, a non-self cycle is reported to the caller.
func followChannelModelMapping(modelMap map[string]string, start string) (string, bool) {
	current := start
	visited := map[string]bool{current: true}
	for {
		mapped, exists := modelMap[current]
		if !exists || mapped == "" {
			return current, false
		}
		if visited[mapped] {
			if mapped == current {
				return current, false
			}
			return "", true
		}
		visited[mapped] = true
		current = mapped
	}
}
