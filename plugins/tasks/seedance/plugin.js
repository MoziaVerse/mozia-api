const MAX_DURATION_SECONDS = 3600;
const MAX_INPUT_IMAGES = 128;
const RESOLUTIONS = ["480p", "720p", "768p", "1080p", "4k"];

export const meta = {
  apiVersion: 1,
  key: "seedance",
  name: { en: "SeedanceCompatible-Videos", zh: "Seedance 兼容视频" },
  description: {
    en: "Seedance-compatible async video generation over /v1/videos",
    zh: "基于 /v1/videos 的 Seedance 兼容异步视频生成",
  },
  version: "1.0.0",
  author: { name: "Mozia" },
  channelTypes: [204],
  models: [
    "seedance-compatible-videos",
    "mozia/video-upscale-1920",
    "mozia/video-upscale-2560",
    "doubao/seedance-2.0",
    "doubao/seedance-2.0-fast-1080p",
  ],
  fetchMode: "per_task",
  upstreams: ["vendor", "new_api"],
  usageSchema: {
    seconds: {
      type: "number",
      unit: "second",
      description: { en: "Video generation unit price", zh: "视频生成单价" },
    },
    input_images: {
      type: "number",
      unit: "count",
      unitLabel: { en: "image", zh: "张", "zh-TW": "張" },
      description: { en: "Input image unit price", zh: "输入图片单价" },
    },
    completion_tokens: {
      type: "number",
      unit: "token",
      description: { en: "Completion token unit price", zh: "输出 Token 单价" },
    },
    total_tokens: {
      type: "number",
      unit: "token",
      description: { en: "Billing token unit price", zh: "计费 Token 单价" },
    },
    resolution: {
      enum: RESOLUTIONS,
      enumLabels: {
        "480p": { en: "480p", zh: "480p" },
        "720p": { en: "720p", zh: "720p" },
        "768p": { en: "768p", zh: "768p" },
        "1080p": { en: "1080p", zh: "1080p" },
        "4k": { en: "4k", zh: "4k" },
      },
      description: { en: "Output video resolution", zh: "输出视频分辨率" },
    },
    video_input: {
      enum: ["none", "video"],
      enumLabels: {
        none: { en: "No reference video", zh: "无参考视频" },
        video: { en: "With reference video", zh: "有参考视频" },
      },
      description: { en: "Reference video input", zh: "参考视频输入" },
    },
  },
  usageExamples: [
    {
      label: "720p · 5s",
      facts: { seconds: 5, input_images: 0, completion_tokens: 108000, total_tokens: 108000, resolution: "720p", video_input: "none" },
    },
    {
      label: "720p · 5s · with reference video",
      facts: { seconds: 5, input_images: 0, completion_tokens: 108000, total_tokens: 108000, resolution: "720p", video_input: "video" },
    },
    {
      label: "1080p · 10s",
      facts: { seconds: 10, input_images: 0, completion_tokens: 486000, total_tokens: 486000, resolution: "1080p", video_input: "none" },
    },
  ],
  protocols: [{ name: "openai_responses", supports: ["stream", "sync", "background"] }, "openai_video"],
};

function trimmed(value) {
  return String(value == null ? "" : value).trim();
}

function plainObject(value) {
  return value && typeof value === "object" && !Array.isArray(value) ? value : null;
}

function apiBase(ctx) {
  const root = trimmed(ctx && ctx.baseUrl).replace(/\/+$/, "");
  if (!root) throw new Error("channel base URL is required");
  return root.endsWith("/v1") ? root : root + "/v1";
}

function authHeaderValue(ctx) {
  const header = trimmed(ctx && ctx.authHeader);
  if (header) {
    return /^bearer\s+/i.test(header) ? header : "Bearer " + header;
  }
  if (trimmed(ctx && ctx.apiKey)) return "Bearer " + trimmed(ctx.apiKey);
  return "";
}

function extractMediaValue(entry) {
  if (typeof entry === "string") return trimmed(entry);
  const obj = plainObject(entry);
  if (!obj) return "";
  if (typeof obj.__fileRef === "string") return obj;
  if (obj.url !== undefined) {
    if (typeof obj.url === "string") return trimmed(obj.url);
    if (plainObject(obj.url) && typeof obj.url.__fileRef === "string") return obj.url;
  }
  for (const field of ["image_url", "video_url", "audio_url"]) {
    const nested = obj[field];
    if (typeof nested === "string") return trimmed(nested);
    const nestedObj = plainObject(nested);
    if (nestedObj) {
      if (typeof nestedObj.__fileRef === "string") return nestedObj;
      if (typeof nestedObj.url === "string") return trimmed(nestedObj.url);
      if (plainObject(nestedObj.url) && typeof nestedObj.url.__fileRef === "string") return nestedObj.url;
    }
  }
  return "";
}

function parseContentSummary(promptField, content) {
  let promptFromContent = "";
  let seenText = false;
  let firstFrameUrl = "";
  let lastFrameUrl = "";
  const referenceImages = [];
  const referenceVideos = [];
  const referenceAudios = [];

  if (content !== undefined) {
    if (!Array.isArray(content)) throw new Error("content must be an array");
    for (const rawItem of content) {
      const item = plainObject(rawItem);
      if (!item) throw new Error("content items must be objects");
      const type = trimmed(item.type).toLowerCase();
      if (type === "text" || type === "input_text") {
        if (seenText) throw new Error("content allows at most one text item; got second text prompt");
        seenText = true;
        promptFromContent = trimmed(item.text);
        continue;
      }
      const role = trimmed(item.role).toLowerCase();
      const mediaUrl = extractMediaValue(item);
      if (!mediaUrl) throw new Error("content media item requires a non-empty url");
      if (type === "image_url" || type === "input_image" || type === "image") {
        if (role === "first_frame") firstFrameUrl = mediaUrl;
        else if (role === "last_frame") lastFrameUrl = mediaUrl;
        else referenceImages.push(mediaUrl);
      } else if (type === "video_url" || type === "video") {
        referenceVideos.push(mediaUrl);
      } else if (type === "audio_url" || type === "audio") {
        referenceAudios.push(mediaUrl);
      }
    }
  }

  const explicitPrompt = trimmed(promptField);
  const prompt = promptFromContent || explicitPrompt;
  const legacyImages = [];
  if (firstFrameUrl) legacyImages.push(firstFrameUrl);
  if (lastFrameUrl) legacyImages.push(lastFrameUrl);
  for (const img of referenceImages) legacyImages.push(img);

  return {
    prompt: prompt,
    firstFrameUrl: firstFrameUrl,
    lastFrameUrl: lastFrameUrl,
    referenceImages: referenceImages,
    referenceVideos: referenceVideos,
    referenceAudios: referenceAudios,
    legacyImages: legacyImages,
    hasMedia: Boolean(firstFrameUrl || lastFrameUrl || referenceImages.length || referenceVideos.length || referenceAudios.length),
  };
}

function resolveDuration(req) {
  const metadata = plainObject(req.metadata);
  const candidates = [req.duration, req.seconds, metadata && metadata.duration];
  for (const candidate of candidates) {
    if (candidate === undefined || candidate === null || candidate === "") continue;
    const parsed = typeof candidate === "number" ? candidate : Number(trimmed(candidate));
    if (!Number.isInteger(parsed) || parsed <= 0) {
      throw new Error("duration is required and must be a positive number of seconds");
    }
    if (parsed > MAX_DURATION_SECONDS) {
      throw new Error("duration must not exceed " + MAX_DURATION_SECONDS + " seconds");
    }
    return parsed;
  }
  throw new Error("duration is required and must be a positive number of seconds");
}

function normalizeBillingResolution(merged, modelName) {
  const raw = trimmed(merged.resolution).toLowerCase();
  if (RESOLUTIONS.includes(raw)) return raw;
  if (raw === "2k") return "4k";
  const size = trimmed(merged.size).toLowerCase().replace("*", "x");
  if (size === "854x480" || size === "480x854") return "480p";
  if (size === "1920x1080" || size === "1080x1920") return "1080p";
  if (size === "3840x2160" || size === "2160x3840") return "4k";
  if (isMiniMaxH3Model(modelName) || isExternalMiniMaxH3Model(modelName) || size.includes("768")) {
    return "768p";
  }
  return "720p";
}

function countInputImages(merged, summary) {
  let count = 0;
  if (Array.isArray(merged.content) && merged.content.length > 0) {
    if (summary.firstFrameUrl) count++;
    if (summary.lastFrameUrl) count++;
    count += summary.referenceImages.length;
  } else if (Array.isArray(merged.images) && merged.images.length > 0) {
    for (const entry of merged.images) {
      if (extractMediaValue(entry)) count++;
    }
  } else if (extractMediaValue(merged.image)) {
    count = 1;
  } else if (extractMediaValue(merged.input_reference)) {
    count = 1;
  }
  if (count > MAX_INPUT_IMAGES) {
    throw new Error("at most " + MAX_INPUT_IMAGES + " input images are supported");
  }
  return count;
}

function estimateVideoTokens(seconds, resolution) {
  let dims = [1280, 720];
  if (resolution === "480p") dims = [854, 480];
  else if (resolution === "768p") dims = [1344, 768];
  else if (resolution === "1080p") dims = [1920, 1080];
  else if (resolution === "4k") dims = [3840, 2160];
  return Math.round((Math.min(seconds, MAX_DURATION_SECONDS) * dims[0] * dims[1] * 24) / 1024);
}

function hasReferenceVideoInput(merged, summary) {
  if (summary && summary.referenceVideos && summary.referenceVideos.length > 0) return true;
  for (const key of ["reference_video", "reference_videos", "referenceVideos", "video_urls", "videos"]) {
    const val = merged[key];
    if (typeof val === "string" && trimmed(val) !== "") return true;
    if (Array.isArray(val) && val.length > 0) return true;
    if (plainObject(val) && Object.keys(val).length > 0) return true;
  }
  return false;
}

function isMiniMaxH3Model(modelName) {
  const lower = trimmed(modelName).toLowerCase();
  return (
    lower === "minimax/minimax-h3-fl2va" || lower === "minimax/minimax-h3-ref2va" || lower === "minimax-h3-fl2va-int8" || lower === "minimax-h3-ref2va-int8"
  );
}

function isExternalMiniMaxH3Model(modelName) {
  return trimmed(modelName).toLowerCase() === "minimax-h3";
}

function explicitMiniMaxH3Size(rawSize) {
  const size = trimmed(rawSize);
  if (!size) return { handled: false, size: "" };
  const lower = size.toLowerCase();
  let separator = "";
  if (lower.includes("x")) separator = "x";
  else if (lower.includes(":")) separator = ":";
  else return { handled: false, size: "" };

  const parts = lower.split(separator);
  if (parts.length !== 2) throw new Error('MiniMax H3 size "' + size + '" is invalid');
  const leftText = trimmed(parts[0]);
  const rightText = trimmed(parts[1]);
  if (!/^-?\d+$/.test(leftText) || !/^-?\d+$/.test(rightText)) {
    throw new Error('MiniMax H3 size "' + size + '" is invalid');
  }
  const left = Number.parseInt(leftText, 10);
  const right = Number.parseInt(rightText, 10);
  if (separator === ":" && left < 32 && right < 32) {
    return { handled: false, size: "" };
  }
  const normalized = String(left) + "x" + String(right);
  if (left <= 0 || right <= 0) {
    throw new Error('MiniMax H3 size "' + normalized + '" must use positive dimensions');
  }
  if (left % 32 !== 0 || right % 32 !== 0) {
    throw new Error('MiniMax H3 size "' + normalized + '" must use width/height multiples of 32');
  }
  if (left * right > 1344 * 768) {
    throw new Error('MiniMax H3 size "' + normalized + '" exceeds the 1344x768 limit');
  }
  return { handled: true, size: normalized };
}

function resolveMiniMaxH3Size(merged) {
  const explicit = explicitMiniMaxH3Size(merged.size);
  if (explicit.handled) return explicit.size;

  let resolution = trimmed(merged.resolution).toLowerCase();
  const ratio = trimmed(merged.ratio || merged.aspect_ratio || merged.size);
  if (!resolution && !ratio) return "";
  if (ratio === "adaptive") {
    throw new Error("MiniMax H3 does not support adaptive ratio in this adapter");
  }
  if (!resolution) resolution = "768p";
  if (resolution === "2k" || resolution === "adaptive") {
    throw new Error('MiniMax H3 does not support resolution "' + resolution + '" in this adapter');
  }
  if (resolution !== "768p") {
    throw new Error('MiniMax H3 requires an explicit size or 768P resolution, got "' + resolution + '"');
  }

  const ratioMap = {
    "": "1344x768",
    "16:9": "1344x768",
    "9:16": "768x1344",
    "1:1": "768x768",
    "4:3": "1024x768",
    "3:4": "768x1024",
    "21:9": "1344x576",
  };
  if (!Object.prototype.hasOwnProperty.call(ratioMap, ratio)) {
    throw new Error('MiniMax H3 does not support ratio "' + ratio + '" in this adapter');
  }
  return ratioMap[ratio];
}

function validateMiniMaxH3Images(modelName, merged, summary) {
  if (summary.referenceVideos.length > 0 || summary.referenceAudios.length > 0) {
    throw new Error("MiniMax H3 does not support reference_video/reference_audio in this adapter");
  }
  let imageCount = summary.legacyImages.length;
  if (imageCount === 0) {
    if (merged.input_reference !== undefined && merged.input_reference !== null && merged.input_reference !== "") {
      imageCount = 1;
    } else if (Array.isArray(merged.images)) {
      imageCount = merged.images.length;
    }
  }
  const lower = trimmed(modelName).toLowerCase();
  if (lower === "minimax/minimax-h3-ref2va" || lower === "minimax-h3-ref2va-int8") {
    if (imageCount === 0) throw new Error("MiniMax H3 ref2va requires at least 1 reference image");
    if (imageCount > 9) throw new Error("MiniMax H3 ref2va supports at most 9 reference images");
  } else if (lower === "minimax/minimax-h3-fl2va" || lower === "minimax-h3-fl2va-int8") {
    if (imageCount > 2) throw new Error("MiniMax H3 fl2va supports at most first+last images");
  }
}

function buildNormalizedPayload(ctx) {
  const rawReq = plainObject(ctx.requestBody) || {};
  const metadata = plainObject(rawReq.metadata) || {};
  const merged = {};
  for (const key of Object.keys(rawReq)) {
    if (key === "metadata" || rawReq[key] === undefined) continue;
    merged[key] = rawReq[key];
  }
  for (const key of Object.keys(metadata)) {
    if (metadata[key] !== undefined) merged[key] = metadata[key];
  }

  const summary = parseContentSummary(rawReq.prompt !== undefined ? rawReq.prompt : merged.prompt, merged.content);
  if (!summary.prompt) throw new Error("prompt is required");
  const duration = resolveDuration(rawReq);

  const originModel = trimmed(ctx.model || rawReq.model);
  const mappedModel = trimmed(ctx.upstreamModel);
  let modelName = mappedModel && mappedModel !== originModel ? mappedModel : originModel || mappedModel;
  if (!modelName) throw new Error("model is required; configure the channel model list and model mapping");

  if ((!mappedModel || mappedModel === originModel) && isExternalMiniMaxH3Model(modelName)) {
    const hasRefs =
      summary.referenceImages.length > 0 ||
      (!Array.isArray(merged.content) &&
        ((merged.input_reference !== undefined && merged.input_reference !== null && merged.input_reference !== "") ||
          (Array.isArray(merged.images) && merged.images.length > 0)));
    modelName = hasRefs ? "minimax/minimax-h3-ref2va" : "minimax/minimax-h3-fl2va";
  }

  const payload = {};
  for (const key of Object.keys(merged)) {
    if (["model", "prompt", "duration", "seconds", "async"].includes(key)) continue;
    payload[key] = merged[key];
  }

  const hasContentArray = Array.isArray(merged.content) && merged.content.length > 0;
  if (isMiniMaxH3Model(modelName)) {
    validateMiniMaxH3Images(modelName, merged, summary);
    const size = resolveMiniMaxH3Size(merged);
    for (const key of ["content", "image", "input_reference", "resolution", "ratio", "aspect_ratio", "size"]) {
      delete payload[key];
    }
    let images = summary.legacyImages.slice();
    if (!hasContentArray) {
      if (merged.input_reference !== undefined && merged.input_reference !== null && merged.input_reference !== "") {
        images = [merged.input_reference];
      } else if (Array.isArray(merged.images) && merged.images.length > 0) {
        images = merged.images.slice();
      } else {
        images = [];
      }
    }
    if (images.length > 0) payload.images = images;
    else if (hasContentArray) delete payload.images;
    if (size) payload.size = size;
  } else {
    delete payload.size;
    delete payload.input_reference;
    const hasImage = payload.image !== undefined;
    const hasImages = payload.images !== undefined;
    const hasRefAssets = payload.ref_assets !== undefined;
    if (!hasContentArray && !hasImage && !hasImages && !hasRefAssets) {
      if (merged.input_reference !== undefined && merged.input_reference !== null && merged.input_reference !== "") {
        payload.image = merged.input_reference;
      } else if (Array.isArray(merged.images) && merged.images.length > 0) {
        payload.images = merged.images;
      }
    }
    if (payload.ratio === undefined && payload.aspect_ratio === undefined && trimmed(merged.size)) {
      payload.ratio = trimmed(merged.size);
    }
  }

  payload.prompt = summary.prompt;
  payload.model = modelName;
  payload.duration = duration;
  payload["async"] = true;

  const inputImages = countInputImages(merged, summary);
  const hasImageInput =
    inputImages > 0 || summary.hasMedia || payload.image !== undefined || (Array.isArray(payload.images) && payload.images.length > 0) || payload.ref_assets !== undefined;

  return {
    payload: payload,
    duration: duration,
    inputImages: inputImages,
    resolution: normalizeBillingResolution(merged, modelName),
    videoInput: hasReferenceVideoInput(merged, summary) ? "video" : "none",
    action: hasImageInput ? "image_to_video" : "text_to_video",
  };
}

function extractVideoUrl(data) {
  const obj = plainObject(data);
  if (!obj) return "";
  const result = plainObject(obj.result);
  if (result) {
    if (Array.isArray(result.data) && result.data.length > 0) {
      const first = plainObject(result.data[0]);
      if (first && trimmed(first.url)) return trimmed(first.url);
    }
    if (trimmed(result.url)) return trimmed(result.url);
  }
  if (Array.isArray(obj.data) && obj.data.length > 0) {
    const first = plainObject(obj.data[0]);
    if (first && trimmed(first.url)) return trimmed(first.url);
  }
  const video = plainObject(obj.video);
  if (video && trimmed(video.url)) return trimmed(video.url);
  if (trimmed(obj.url)) return trimmed(obj.url);
  if (trimmed(obj.video_url)) return trimmed(obj.video_url);
  if (typeof obj.output === "string" && trimmed(obj.output)) return trimmed(obj.output);
  const outputObj = plainObject(obj.output);
  if (outputObj && trimmed(outputObj.url)) return trimmed(outputObj.url);
  if (Array.isArray(obj.output)) {
    for (const item of obj.output) {
      if (typeof item === "string" && trimmed(item)) return trimmed(item);
      const itemObj = plainObject(item);
      if (itemObj && trimmed(itemObj.url)) return trimmed(itemObj.url);
    }
  }
  return "";
}

function parseFailureMessage(body) {
  const errField = body.error;
  if (typeof errField === "string" && trimmed(errField)) return trimmed(errField);
  const errObj = plainObject(errField);
  if (errObj && trimmed(errObj.message)) return trimmed(errObj.message);
  if (trimmed(body.message)) return trimmed(body.message);
  if (trimmed(body.reason)) return trimmed(body.reason);
  return "seedance-compatible-videos task " + trimmed(body.status || "failed").toLowerCase();
}

function extractUsageTokens(data) {
  const obj = plainObject(data);
  const usage = obj ? plainObject(obj.usage) : null;
  if (!usage) return null;
  const completionTokens = Number(usage.completion_tokens || 0);
  let totalTokens = Number(usage.total_tokens || 0);
  if (totalTokens <= 0 && completionTokens > 0) totalTokens = completionTokens;
  if (totalTokens <= 0 && completionTokens <= 0) return null;
  return {
    completion_tokens: Math.max(0, Math.trunc(completionTokens)),
    total_tokens: Math.max(0, Math.trunc(totalTokens)),
  };
}

function positiveDuration(value) {
  if (typeof value === "number") return value > 0 ? value : null;
  if (typeof value === "string" && trimmed(value)) {
    const parsed = Number.parseFloat(trimmed(value));
    return Number.isFinite(parsed) && parsed > 0 ? parsed : null;
  }
  return null;
}

function responsesInput(req) {
  const texts = [];
  const images = [];
  const input = req.input;
  if (typeof input === "string") texts.push(input);
  else if (Array.isArray(input)) {
    for (const item of input) {
      if (typeof item === "string") {
        texts.push(item);
        continue;
      }
      const obj = plainObject(item);
      if (!obj) continue;
      const parts = obj.content === undefined ? [obj] : Array.isArray(obj.content) ? obj.content : [obj.content];
      for (const part of parts) {
        if (typeof part === "string") {
          texts.push(part);
          continue;
        }
        const partObj = plainObject(part);
        if (!partObj) continue;
        if (["input_text", "text"].includes(partObj.type) && typeof partObj.text === "string") {
          texts.push(partObj.text);
        }
        if (["input_image", "image_url"].includes(partObj.type)) {
          const url = extractMediaValue(partObj);
          if (typeof url === "string" && url) images.push(url);
        }
      }
    }
  }
  return {
    prompt: texts.map(trimmed).filter(Boolean).join("\n"),
    images: images,
  };
}

function responsesVideoText(ctx) {
  const artifact = ctx && ctx.artifacts && ctx.artifacts.video;
  const url = trimmed(artifact && artifact.url);
  if (!url) throw new Error("video artifact is unavailable");
  const escaped = url.replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
  return '<video controls src="' + escaped + '"></video>';
}

export function buildSubmitRequest(ctx) {
  const normalized = buildNormalizedPayload(ctx);
  const headers = {
    Accept: "application/json",
    "Content-Type": "application/json",
  };
  const auth = authHeaderValue(ctx);
  if (auth) headers.Authorization = auth;

  const clientHeaders = plainObject(ctx.requestHeaders) || {};
  const idempotencyKey = trimmed(clientHeaders["Idempotency-Key"]) || trimmed(ctx.publicTaskId);
  if (idempotencyKey) headers["Idempotency-Key"] = idempotencyKey;

  return {
    url: apiBase(ctx) + "/videos",
    method: "POST",
    headers: headers,
    body: normalized.payload,
    action: normalized.action,
    rewriteModel: normalized.payload.model,
  };
}

export function parseSubmitResponse(_ctx, resp) {
  const body = plainObject(resp && resp.body);
  const taskId = body ? trimmed(body.task_id || body.id) : "";
  if (!taskId) throw new Error("empty task_id from seedance-compatible-videos upstream");
  return { taskId: taskId, taskData: body };
}

export function extractUsage(ctx) {
  const normalized = buildNormalizedPayload(ctx);
  if (ctx.usagePurpose === "billing_ratios") {
    return { duration: normalized.duration };
  }
  const estimatedTokens = estimateVideoTokens(normalized.duration, normalized.resolution);
  return {
    seconds: normalized.duration,
    input_images: normalized.inputImages,
    completion_tokens: estimatedTokens,
    total_tokens: estimatedTokens,
    resolution: normalized.resolution,
    video_input: normalized.videoInput,
  };
}

export function extractUsageOnComplete(task, result, body) {
  const raw = plainObject(body) || plainObject(task && task.data) || plainObject(result && result.data);
  const facts = {};
  const tokens = extractUsageTokens(raw) || extractUsageTokens(task && task.data) || extractUsageTokens(result && result.data);
  if (tokens) {
    facts.completion_tokens = tokens.completion_tokens;
    facts.total_tokens = tokens.total_tokens;
  }
  if (raw) {
    const dur = positiveDuration(raw.duration) ?? positiveDuration(raw.seconds);
    if (dur !== null && dur <= MAX_DURATION_SECONDS) facts.seconds = dur;
    const content = plainObject(raw.content);
    const res = trimmed((content && content.resolution) || raw.resolution).toLowerCase();
    if (RESOLUTIONS.includes(res)) facts.resolution = res;
  }
  return facts;
}

export function buildQueryRequest(ctx) {
  const taskId = trimmed(ctx && ctx.taskId);
  if (!taskId) throw new Error("invalid task_id");
  const headers = { Accept: "application/json" };
  const auth = authHeaderValue(ctx);
  if (auth) headers.Authorization = auth;
  return {
    url: apiBase(ctx) + "/videos/" + encodeURIComponent(taskId),
    method: "GET",
    headers: headers,
  };
}

export function parseTaskResult(_ctx, body) {
  const obj = plainObject(body);
  if (!obj) throw new Error("seedance-compatible-videos task response must be a JSON object");
  const rawStatus = trimmed(obj.status).toLowerCase();
  const taskId = trimmed(obj.task_id || obj.id);
  const out = {};
  if (taskId) out.taskId = taskId;
  if (typeof obj.progress === "number" && Number.isFinite(obj.progress)) {
    out.progress = Math.trunc(obj.progress) + "%";
  }

  if (rawStatus === "pending") {
    out.status = "SUBMITTED";
  } else if (rawStatus === "queued") {
    out.status = "QUEUED";
  } else if (rawStatus === "running" || rawStatus === "processing" || rawStatus === "in_progress") {
    out.status = "IN_PROGRESS";
  } else if (["succeeded", "completed", "success", "done"].includes(rawStatus)) {
    out.status = "SUCCESS";
    const url = extractVideoUrl(obj);
    if (url) out.url = url;
  } else if (["failed", "error", "timeout", "timed_out", "expired", "cancelled", "canceled"].includes(rawStatus)) {
    out.status = "FAILURE";
    out.reason = parseFailureMessage(obj);
  } else {
    out.status = "UNKNOWN";
    out.reason = "unknown seedance-compatible-videos task status: " + trimmed(obj.status);
  }

  const tokens = extractUsageTokens(obj);
  if (tokens) {
    out.completionTokens = tokens.completion_tokens;
    out.totalTokens = tokens.total_tokens;
  }
  return out;
}

export function listArtifacts(task) {
  return task.status === "SUCCESS" ? [{ key: "video", type: "video", mimeType: "video/mp4" }] : [];
}

export function buildContentRequest(ctx) {
  if (ctx.artifactKey !== "video") throw new Error("artifact_not_found");
  const directUrl = extractVideoUrl(ctx.data);
  if (directUrl) {
    return { url: directUrl, method: ctx.clientRequest.method, credentialless: true };
  }
  const upstreamId = trimmed(ctx.upstreamTaskId);
  if (!upstreamId) throw new Error("artifact_not_found");
  const headers = {};
  const auth = authHeaderValue(ctx);
  if (auth) headers.Authorization = auth;
  return {
    url: apiBase(ctx) + "/videos/" + encodeURIComponent(upstreamId) + "/content",
    method: ctx.clientRequest.method,
    headers: headers,
    credentialless: false,
  };
}

export const protocols = {
  openai_responses: {
    decodeRequest: function (ctx) {
      if (!ctx.body || ctx.body.kind !== "json") throw new Error("JSON body required");
      const req = plainObject(ctx.body.value);
      if (!req) throw new Error("request body must be an object");
      const model = trimmed(req.model);
      if (!model) throw new Error("model is required");
      if (req.input !== undefined && typeof req.input !== "string" && !Array.isArray(req.input)) {
        throw new Error("input must be a string or array");
      }
      if (req.images !== undefined && !Array.isArray(req.images)) throw new Error("images must be an array");
      if (req.metadata !== undefined && !plainObject(req.metadata)) throw new Error("metadata must be an object");
      const input = responsesInput(req);
      const prompt = input.prompt || trimmed(req.prompt);
      if (!prompt) throw new Error("input is required");
      const images = [];
      for (const img of [req.image, req.input_reference].concat(req.images || [], input.images)) {
        if (typeof img === "string" && trimmed(img) && !images.includes(trimmed(img))) images.push(trimmed(img));
      }
      const requestBody = { model: model, prompt: prompt };
      if (images.length > 0) requestBody.images = images;
      if (req.duration !== undefined) requestBody.duration = req.duration;
      else if (req.seconds !== undefined) requestBody.duration = req.seconds;
      else requestBody.duration = 5;
      for (const key of ["size", "ratio", "aspect_ratio", "resolution", "metadata"]) {
        if (req[key] !== undefined) requestBody[key] = req[key];
      }
      const normalized = buildNormalizedPayload({
        model: model,
        upstreamModel: ctx.upstreamModel || model,
        requestBody: requestBody,
      });
      return { kind: "submit", model: model, action: normalized.action, requestBody: requestBody };
    },
    renderEvents: function (ctx, task, previousState) {
      const status = trimmed(task.status || "UNKNOWN").toUpperCase();
      const value = Number(String(task.progress || "").replace("%", ""));
      const progress = Number.isFinite(value) && value >= 0 && value <= 100 ? value : null;
      const state = { status: status, progress: progress };
      if (status === "SUCCESS") {
        const text = responsesVideoText(ctx);
        const events = previousState && previousState.status === status ? [] : [{ type: "output", data: text }];
        return { events: events, state: state, done: true };
      }
      if (status === "FAILURE") {
        return {
          events: [{ type: "error", code: "task_failed", message: task.fail_reason || "task failed" }],
          state: state,
          done: true,
        };
      }
      if (previousState && previousState.status === status && previousState.progress === progress) {
        return { events: [], state: state, done: false };
      }
      const event = { type: "progress", message: status.toLowerCase() };
      if (progress !== null) event.progress = progress;
      return { events: [event], state: state, done: false };
    },
    renderFinal: function (ctx) {
      return {
        output: [
          {
            type: "message",
            status: "completed",
            role: "assistant",
            content: [{ type: "output_text", text: responsesVideoText(ctx), annotations: [], logprobs: [] }],
          },
        ],
        metadata: { vendor: "seedance" },
      };
    },
  },
  openai_video: {
    decodeRequest: function (ctx) {
      if (!ctx.body || (ctx.body.kind !== "json" && ctx.body.kind !== "multipart")) {
        throw new Error("JSON or multipart body required");
      }
      let req;
      if (ctx.body.kind === "json") {
        req = plainObject(ctx.body.value);
        if (!req) throw new Error("JSON object required");
      } else {
        req = {};
        const fields = ctx.body.fields || {};
        for (const name of Object.keys(fields)) {
          if (fields[name].length > 1) throw new Error(name + " must be provided once");
          req[name] = fields[name][0];
        }
        if (req.metadata !== undefined) {
          let parsed;
          try {
            parsed = JSON.parse(req.metadata);
          } catch (e) {
            throw new Error("metadata must be a JSON object string", { cause: e });
          }
          if (!plainObject(parsed)) throw new Error("metadata must be a JSON object string");
          req.metadata = parsed;
        }
        const files = ctx.body.files || [];
        for (const file of files) {
          if (file.field !== "input_reference") throw new Error("unexpected file field: " + file.field);
        }
        if (files.length > 1) throw new Error("input_reference must be provided once");
        if (files.length === 1) {
          req.input_reference = { __fileRef: files[0].ref, encoding: "dataUrl" };
        }
      }
      const requestBody = Object.assign({}, req, { model: ctx.model });
      const normalized = buildNormalizedPayload({
        model: ctx.model,
        upstreamModel: ctx.upstreamModel || ctx.model,
        requestBody: requestBody,
      });
      return { kind: "submit", model: ctx.model, action: normalized.action, requestBody: requestBody };
    },
    render: function (ctx, task) {
      const data = plainObject(task.data) || {};
      const output = { object: "video" };
      const dur = positiveDuration(data.duration) ?? positiveDuration(data.seconds);
      if (dur !== null) output.seconds = String(dur);
      const usage = extractUsageTokens(data);
      if (usage && usage.total_tokens > 0) {
        output.usage = usage;
      }
      if (task.status === "SUCCESS") {
        const directUrl = extractVideoUrl(data);
        const artifactUrl = trimmed(ctx && ctx.artifacts && ctx.artifacts.video && ctx.artifacts.video.url);
        const resolvedUrl = directUrl || artifactUrl;
        if (resolvedUrl) {
          output.content_url = resolvedUrl;
          output.metadata = { url: resolvedUrl };
        }
      } else if (task.status === "FAILURE") {
        output.error = { code: "task_failed", message: task.fail_reason || parseFailureMessage(data) };
      }
      return output;
    },
  },
};
