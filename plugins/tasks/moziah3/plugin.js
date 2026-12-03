const DEFAULT_UPSTREAM_MODEL = "MiniMax/MiniMax-H3";
const DECLARED_MODELS = [
  "minimax/minimax-h3-t2va",
  "minimax/minimax-h3-fl2va",
  "minimax/minimax-h3-ref2va",
  "minimax/minimax-h3-fl2va-lora",
  "minimax/minimax-h3-ref2va-lora",
  "minimax/minimax-h3-fl2va-vdn",
];
const MIN_DURATION = 4;
const MAX_DURATION = 15;
const VDN_DURATION = 345 / 24;
const VDN_MAX_PROMPT_CHARS = 16384;
const MAX_CONDITION_ITEMS = 128;

const IMAGE_UNIT_LABEL = { en: "image", zh: "张", "zh-TW": "張" };

const SECONDS_FIELD = {
  type: "number",
  unit: "second",
  description: { en: "Video generation unit price", zh: "视频生成单价" },
};

const INPUT_IMAGES_FIELD = {
  type: "number",
  unit: "count",
  unitLabel: IMAGE_UNIT_LABEL,
  description: { en: "Input image unit price", zh: "输入图片单价" },
};

const TASK_FIELD = {
  enum: ["t2va", "fl2va", "ref2va"],
  enumLabels: {
    t2va: { en: "Text to video (t2va)", zh: "文生视频（t2va）" },
    fl2va: { en: "First/last frame (fl2va)", zh: "首尾帧生视频（fl2va）" },
    ref2va: { en: "Reference to video (ref2va)", zh: "参考生视频（ref2va）" },
  },
  description: { en: "H3 generation task mode", zh: "H3 生成任务模式" },
};

export const meta = {
  apiVersion: 1,
  key: "moziah3",
  name: { en: "Mozia H3", zh: "Mozia H3" },
  description: {
    en: "Self-hosted MiniMax H3 SGLang Diffusion video generation (t2va, fl2va, ref2va)",
    zh: "自部署 MiniMax H3 SGLang Diffusion 异步视频生成（文生、首尾帧、参考生视频）",
  },
  version: "1.0.0",
  author: { name: "Mozia" },
  channelTypes: [207, 208],
  models: DECLARED_MODELS,
  fetchMode: "per_task",
  upstreams: ["vendor", "new_api"],
  usageSchema: {
    seconds: SECONDS_FIELD,
    input_images: INPUT_IMAGES_FIELD,
    task: TASK_FIELD,
  },
  usageExamples: [
    { label: "t2va · 5s", facts: { seconds: 5, input_images: 0, task: "t2va" } },
    { label: "fl2va · 8s · 2 images", facts: { seconds: 8, input_images: 2, task: "fl2va" } },
    { label: "ref2va · 10s · 6 images", facts: { seconds: 10, input_images: 6, task: "ref2va" } },
  ],
  routes: [
    { method: "POST", path: "/v1/video/generations", type: "submit", decode: "createVideo", render: "videoCreated" },
    { method: "GET", path: "/v1/video/generations/:task_id", type: "query", render: "videoStatus" },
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
  const root = String(ctx.baseUrl || "").replace(/\/+$/, "");
  if (ctx.upstream && ctx.upstream.kind === "new_api") {
    return root + "/moziah3/v1";
  }
  return root.endsWith("/v1") ? root : root + "/v1";
}

function extractMediaValue(entry) {
  if (typeof entry === "string") return trimmed(entry);
  const obj = plainObject(entry);
  if (!obj) return "";
  if (plainObject(obj.__fileRef) || typeof obj.__fileRef === "string") return obj;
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
  let firstFrame = "";
  let lastFrame = "";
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
      const media = extractMediaValue(item);
      if (!media) throw new Error("content media item requires a non-empty url");
      if (type === "image_url" || type === "input_image" || type === "image") {
        if (role === "first_frame") firstFrame = media;
        else if (role === "last_frame") lastFrame = media;
        else referenceImages.push(media);
      } else if (type === "video_url" || type === "video") {
        referenceVideos.push(media);
      } else if (type === "audio_url" || type === "audio") {
        referenceAudios.push(media);
      }
    }
  }

  return {
    prompt: trimmed(promptField) || promptFromContent,
    firstFrame: firstFrame,
    lastFrame: lastFrame,
    referenceImages: referenceImages,
    referenceVideos: referenceVideos,
    referenceAudios: referenceAudios,
  };
}

function targetForSize(size) {
  const normalized = trimmed(size).toLowerCase().replace("*", "x");
  if (normalized === "1344x768" || normalized === "768x448") return { shortEdge: 768, ratio: "16:9" };
  if (normalized === "768x1344" || normalized === "448x768") return { shortEdge: 768, ratio: "9:16" };
  if (normalized === "1024x768") return { shortEdge: 768, ratio: "4:3" };
  if (normalized === "768x1024") return { shortEdge: 768, ratio: "3:4" };
  if (normalized === "768x768") return { shortEdge: 768, ratio: "1:1" };
  return { shortEdge: 0, ratio: "" };
}

function parseNumberField(value, name) {
  if (value === undefined || value === null || value === "") return undefined;
  const parsed = typeof value === "number" ? value : Number(trimmed(value));
  if (!Number.isFinite(parsed)) throw new Error(name + " must be a number");
  return parsed;
}

function isVDNModel(modelNames) {
  for (const name of modelNames) {
    const lower = trimmed(name).toLowerCase();
    if (lower && (lower === "minimax/minimax-h3-fl2va-vdn" || lower.endsWith("-vdn"))) {
      return true;
    }
  }
  return false;
}

function inferTaskMode(explicitTask, clientModelNames, upstreamModel, hasConditions, hasReferenceOnly) {
  const rawTask = trimmed(explicitTask).toLowerCase();
  if (rawTask) return rawTask;
  for (const name of clientModelNames) {
    const lower = trimmed(name).toLowerCase();
    if (lower.includes("t2va")) return "t2va";
    if (lower.includes("fl2va")) return "fl2va";
    if (lower.includes("ref2va")) return "ref2va";
  }
  const lowerUpstream = trimmed(upstreamModel).toLowerCase();
  if (lowerUpstream.includes("ref2va")) return "ref2va";
  if (lowerUpstream.includes("fl2va")) return "fl2va";
  if (hasReferenceOnly) return "ref2va";
  return hasConditions ? "fl2va" : "t2va";
}

function normalizeVDNRequest(ctx) {
  const rawReq = plainObject(ctx.requestBody) || {};
  const merged = {};
  if (rawReq.metadata !== undefined) {
    const metadata = plainObject(rawReq.metadata);
    if (!metadata) throw new Error("metadata must be an object");
    for (const key of Object.keys(metadata)) {
      if (metadata[key] !== undefined) merged[key] = metadata[key];
    }
  }
  for (const key of Object.keys(rawReq)) {
    if (key === "metadata" || rawReq[key] === undefined) continue;
    merged[key] = rawReq[key];
  }

  for (const key of Object.keys(merged)) {
    if (
      [
        "model",
        "prompt",
        "seed",
        "content",
        "first_frame",
        "last_frame",
        "input_reference",
        "image",
        "images",
        "__vdnFiles",
      ].includes(key)
    ) {
      continue;
    }
    let expected = "";
    if (key === "duration" || key === "seconds") expected = String(VDN_DURATION);
    else if (key === "size") expected = "1344x768";
    else if (key === "resolution") expected = "768p";
    else if (key === "ratio" || key === "aspect_ratio") expected = "16:9";
    else throw new Error('MoziaH3-VDN does not support parameter "' + key + '"');

    let actual = trimmed(merged[key]);
    if (key === "size") {
      actual = actual.toLowerCase().replace("*", "x");
      if (actual === "768x448") actual = expected;
    } else if (key === "resolution") {
      actual = actual.toLowerCase().replace(/p$/, "") + "p";
    }
    let matches = actual === expected;
    if (key === "duration" || key === "seconds") {
      const actualNum = typeof merged[key] === "number" ? merged[key] : Number(actual);
      matches = Number.isFinite(actualNum) && actualNum === VDN_DURATION;
    }
    if (!matches) {
      throw new Error("MoziaH3-VDN fixes " + key + " at " + expected + "; omit this parameter or use the fixed value");
    }
  }

  const summary = parseContentSummary(merged.prompt, merged.content);
  if (summary.referenceImages.length + summary.referenceVideos.length + summary.referenceAudios.length > 0) {
    throw new Error("MoziaH3-VDN accepts first_frame and last_frame, not reference materials");
  }
  const promptLen = Array.from(summary.prompt).length;
  if (promptLen === 0 || promptLen > VDN_MAX_PROMPT_CHARS) {
    throw new Error("prompt must contain 1–16384 characters");
  }

  let seedValue = null;
  if (merged.seed !== undefined && merged.seed !== null && trimmed(merged.seed) !== "") {
    const rawSeed = typeof merged.seed === "number" ? String(merged.seed) : trimmed(merged.seed);
    if (!/^-?\d+$/.test(rawSeed)) throw new Error("seed must be an integer");
    const parsedSeed = Number(rawSeed);
    if (!Number.isSafeInteger(parsedSeed)) throw new Error("seed must be an integer");
    seedValue = parsedSeed;
  }

  const sources = {
    first_frame: summary.firstFrame || "",
    last_frame: summary.lastFrame || "",
  };
  for (const key of ["first_frame", "last_frame", "input_reference", "image"]) {
    if (merged[key] === undefined || merged[key] === null) continue;
    const frame = key === "input_reference" || key === "image" ? "first_frame" : key;
    if (typeof merged[key] !== "string" || !trimmed(merged[key])) {
      throw new Error(key + " must be an image URL or data URL");
    }
    if (sources[frame]) throw new Error("duplicate " + frame);
    sources[frame] = trimmed(merged[key]);
  }
  if (merged.images !== undefined) {
    if (!Array.isArray(merged.images)) throw new Error("images must be an array");
    if (merged.images.length > 2) throw new Error("MoziaH3-VDN accepts at most two images (first and last frame)");
    for (let i = 0; i < merged.images.length; i++) {
      const frame = i === 0 ? "first_frame" : "last_frame";
      const val = merged.images[i];
      if (typeof val !== "string" || !trimmed(val) || sources[frame]) {
        throw new Error("duplicate or empty " + frame);
      }
      sources[frame] = trimmed(val);
    }
  }

  const uploadedFiles = plainObject(merged.__vdnFiles) || {};
  for (const frame of ["first_frame", "last_frame"]) {
    if (uploadedFiles[frame] && sources[frame]) {
      throw new Error("duplicate " + frame);
    }
  }

  const upstreamModel = trimmed(ctx.upstreamModel || ctx.model || merged.model) || "minimax/minimax-h3-fl2va-vdn";
  const parts = [
    { name: "model", value: upstreamModel },
    { name: "prompt", value: summary.prompt },
  ];
  if (seedValue !== null) {
    parts.push({ name: "seed", value: String(seedValue) });
  }
  let frameCount = 0;
  for (const frame of ["first_frame", "last_frame"]) {
    const uploaded = plainObject(uploadedFiles[frame]);
    if (uploaded && typeof uploaded.ref === "string") {
      parts.push({ name: frame, fileRef: uploaded.ref, filename: trimmed(uploaded.filename) || frame + ".png" });
      frameCount++;
    } else if (sources[frame]) {
      parts.push({ name: frame, value: { __vdnFrameSource: sources[frame] } });
      frameCount++;
    }
  }

  const newApiBody = { model: upstreamModel, prompt: summary.prompt };
  if (seedValue !== null) newApiBody.seed = seedValue;
  for (const frame of ["first_frame", "last_frame"]) {
    const uploaded = plainObject(uploadedFiles[frame]);
    if (uploaded && typeof uploaded.ref === "string") {
      newApiBody[frame] = { __fileRef: uploaded.ref, encoding: "dataUrl" };
    } else if (sources[frame]) {
      newApiBody[frame] = sources[frame];
    }
  }

  return {
    vdn: true,
    upstreamModel: upstreamModel,
    parts: parts,
    body: newApiBody,
    duration: VDN_DURATION,
    inputImages: frameCount,
    taskMode: "fl2va",
    action: frameCount > 0 ? "image_to_video" : "text_to_video",
  };
}

function normalizeH3Request(ctx) {
  const rawReq = plainObject(ctx.requestBody) || {};
  if (isVDNModel([ctx.model, ctx.upstreamModel, rawReq.model])) {
    return normalizeVDNRequest(ctx);
  }
  const merged = {};
  if (rawReq.metadata !== undefined) {
    const metadata = plainObject(rawReq.metadata);
    if (!metadata) throw new Error("metadata must be an object");
    for (const key of Object.keys(metadata)) {
      if (metadata[key] !== undefined) merged[key] = metadata[key];
    }
  }
  for (const key of Object.keys(rawReq)) {
    if (key === "metadata" || rawReq[key] === undefined) continue;
    merged[key] = rawReq[key];
  }

  const summary = parseContentSummary(merged.prompt, merged.content);
  if (!summary.prompt) throw new Error("prompt is required");
  if (!summary.firstFrame && merged.first_frame !== undefined && merged.first_frame !== null) {
    const ff = extractMediaValue(merged.first_frame);
    if (ff) summary.firstFrame = ff;
  }
  if (!summary.lastFrame && merged.last_frame !== undefined && merged.last_frame !== null) {
    const lf = extractMediaValue(merged.last_frame);
    if (lf) summary.lastFrame = lf;
  }

  const rawTarget = plainObject(merged.target);
  if (merged.target !== undefined && !rawTarget) throw new Error("target must be an object");

  let duration = rawTarget && rawTarget.duration_seconds !== undefined ? rawTarget.duration_seconds : merged.duration;
  if (duration === undefined || duration === null || duration === "") duration = merged.seconds;
  const durationNum = parseNumberField(duration, "duration");
  if (durationNum === undefined || durationNum < MIN_DURATION || durationNum > MAX_DURATION) {
    throw new Error("MoziaH3 duration must be between " + MIN_DURATION + " and " + MAX_DURATION + " seconds");
  }

  if (merged.conditions !== undefined && !Array.isArray(merged.conditions)) {
    throw new Error("conditions must be an array");
  }
  const hasExplicitConditions = Array.isArray(merged.conditions) && merged.conditions.length > 0;
  const hasContentItems = Array.isArray(merged.content) && merged.content.length > 0;
  const rawImages = [];
  if (Array.isArray(merged.images)) {
    for (const img of merged.images) {
      const media = extractMediaValue(img);
      if (media) rawImages.push(media);
    }
  }
  if (rawImages.length === 0) {
    const single = extractMediaValue(merged.image) || extractMediaValue(merged.input_reference);
    if (single) rawImages.push(single);
  }
  if (hasExplicitConditions && (hasContentItems || rawImages.length > 0)) {
    throw new Error("conditions cannot be mixed with content or images");
  }

  const hasReferenceMedia = summary.referenceImages.length > 0 || summary.referenceVideos.length > 0 || summary.referenceAudios.length > 0;
  const preliminaryHasConditions =
    hasExplicitConditions || Boolean(summary.firstFrame) || Boolean(summary.lastFrame) || hasReferenceMedia || rawImages.length > 0;

  let taskMode = inferTaskMode(merged.task, [ctx.model, merged.model], ctx.upstreamModel, preliminaryHasConditions, hasReferenceMedia);
  if (taskMode !== "t2va" && taskMode !== "fl2va" && taskMode !== "ref2va") {
    throw new Error("MoziaH3 task must be t2va, fl2va or ref2va");
  }

  const conditions = [];
  if (hasExplicitConditions) {
    for (const item of merged.conditions) {
      const cond = plainObject(item);
      if (!cond) throw new Error("condition item must be an object");
      const copy = { type: trimmed(cond.type), uri: cond.uri };
      if (trimmed(cond.role)) copy.role = trimmed(cond.role);
      if (cond.frame_index !== undefined && cond.frame_index !== null) {
        copy.frame_index = Math.trunc(Number(cond.frame_index));
      }
      if (cond.start_time_seconds !== undefined && cond.start_time_seconds !== null) {
        const startSec = Number(cond.start_time_seconds);
        if (!Number.isFinite(startSec) || startSec < 0) {
          throw new Error("condition start_time_seconds must be a non-negative number");
        }
        copy.start_time_seconds = startSec;
      }
      conditions.push(copy);
    }
  } else {
    if (summary.firstFrame) {
      conditions.push({ type: "image", uri: summary.firstFrame, role: "keyframe", frame_index: 0 });
    }
    if (summary.lastFrame) {
      conditions.push({ type: "image", uri: summary.lastFrame, role: "keyframe", frame_index: -1 });
    }
    for (const img of summary.referenceImages) {
      conditions.push({ type: "image", uri: img, role: "reference" });
    }
    for (const vid of summary.referenceVideos) {
      conditions.push({ type: "video", uri: vid, role: "reference" });
    }
    for (const aud of summary.referenceAudios) {
      conditions.push({ type: "audio", uri: aud, role: "reference" });
    }
    if (!hasContentItems) {
      for (let i = 0; i < rawImages.length; i++) {
        if (taskMode === "fl2va") {
          const item = { type: "image", uri: rawImages[i], role: "keyframe", frame_index: 0 };
          if (i === 1) item.frame_index = -1;
          conditions.push(item);
        } else {
          conditions.push({ type: "image", uri: rawImages[i], role: "reference" });
        }
      }
    }
  }

  if (merged.preserve_reference_audio === true) {
    for (const cond of conditions) {
      if (cond.type === "video") cond.type = "video_audio";
    }
  }

  if (taskMode === "fl2va" && conditions.length === 0) {
    taskMode = "t2va";
  } else if (taskMode === "t2va" && conditions.length > 0) {
    throw new Error("MoziaH3 t2va task does not accept conditions");
  } else if (taskMode === "ref2va" && conditions.length === 0) {
    throw new Error("MoziaH3 ref2va task requires reference material");
  }

  const sizePreset = targetForSize(merged.size);
  let shortEdge = rawTarget && rawTarget.short_edge !== undefined ? Number(rawTarget.short_edge) : 0;
  if (!shortEdge) {
    if (merged.resolution !== undefined && merged.resolution !== null && trimmed(merged.resolution) !== "") {
      const cleaned = trimmed(merged.resolution).toLowerCase().replace(/p$/, "");
      const parsed = Number.parseInt(cleaned, 10);
      if (!Number.isInteger(parsed) || parsed <= 0) {
        throw new Error("resolution must be a positive number such as 768 or 768p");
      }
      shortEdge = parsed;
    } else {
      shortEdge = sizePreset.shortEdge || 768;
    }
  }
  let aspectRatio = rawTarget && trimmed(rawTarget.aspect_ratio) ? trimmed(rawTarget.aspect_ratio) : "";
  if (!aspectRatio) {
    aspectRatio = trimmed(merged.ratio) || trimmed(merged.aspect_ratio) || sizePreset.ratio || "16:9";
  }

  const target = {
    short_edge: shortEdge,
    aspect_ratio: aspectRatio,
    duration_seconds: durationNum,
  };

  let upstreamModel = DEFAULT_UPSTREAM_MODEL;
  if (ctx.upstream && ctx.upstream.kind === "new_api") {
    upstreamModel = trimmed(ctx.upstreamModel || ctx.model) || DEFAULT_UPSTREAM_MODEL;
  } else if (trimmed(ctx.upstreamModel) && trimmed(ctx.upstreamModel) !== trimmed(ctx.model)) {
    upstreamModel = trimmed(ctx.upstreamModel);
  }

  const body = {
    model: upstreamModel,
    task: taskMode,
    prompt: summary.prompt,
  };
  if (conditions.length > 0) body.conditions = conditions;
  body.target = target;
  if (taskMode === "fl2va" || taskMode === "t2va") {
    body.seconds = durationNum;
  }
  if (merged.seed !== undefined && merged.seed !== null) {
    body.seed = Math.trunc(Number(merged.seed));
  }
  body.num_outputs_per_prompt =
    merged.num_outputs_per_prompt !== undefined && merged.num_outputs_per_prompt !== null ? Math.trunc(Number(merged.num_outputs_per_prompt)) : 1;
  body.num_inference_steps =
    merged.num_inference_steps !== undefined && merged.num_inference_steps !== null ? Math.trunc(Number(merged.num_inference_steps)) : 20;
  body.flow_shift = merged.flow_shift !== undefined && merged.flow_shift !== null ? Number(merged.flow_shift) : 12.0;
  body.audio_flow_shift =
    merged.audio_flow_shift !== undefined && merged.audio_flow_shift !== null ? Number(merged.audio_flow_shift) : taskMode === "ref2va" ? 3.0 : 2.0;
  body.quality = trimmed(merged.quality) || "lossless";
  body.output_compression = merged.output_compression !== undefined && merged.output_compression !== null ? Math.trunc(Number(merged.output_compression)) : 100;
  if (typeof merged.preserve_reference_audio === "boolean") {
    body.preserve_reference_audio = merged.preserve_reference_audio;
  }

  if (conditions.length > MAX_CONDITION_ITEMS) {
    throw new Error("MoziaH3 supports at most " + MAX_CONDITION_ITEMS + " condition items");
  }
  let inputImages = 0;
  for (const cond of conditions) {
    if (cond.type === "image") inputImages++;
  }

  return {
    body: body,
    duration: durationNum,
    inputImages: inputImages,
    taskMode: taskMode,
    action: conditions.length > 0 ? "image_to_video" : "text_to_video",
  };
}

function normalizePublicStatus(status) {
  const upper = trimmed(status).toUpperCase();
  if (upper === "NOT_START" || upper === "SUBMITTED" || upper === "QUEUED") return "queued";
  if (upper === "IN_PROGRESS") return "running";
  if (upper === "SUCCESS") return "succeeded";
  if (upper === "FAILURE") return "failed";
  if (upper === "CANCELLED" || upper === "CANCELED") return "cancelled";
  if (upper === "EXPIRED") return "expired";
  return "unknown";
}

function normalizePublicProgress(publicStatus, rawProgress) {
  if (["succeeded", "failed", "cancelled", "expired"].includes(publicStatus)) return 100;
  const cleaned = trimmed(String(rawProgress || "").replace("%", ""));
  if (!cleaned) return 0;
  const parsed = Number.parseInt(cleaned, 10);
  if (!Number.isFinite(parsed) || parsed < 0) return 0;
  return parsed > 100 ? 100 : parsed;
}

function positiveDuration(value) {
  if (typeof value === "number") return value > 0 ? value : null;
  if (typeof value === "string" && trimmed(value)) {
    const parsed = Number.parseFloat(trimmed(value));
    return Number.isFinite(parsed) && parsed > 0 ? parsed : null;
  }
  return null;
}

function applyPublicTaskMetadata(data, output) {
  const raw = plainObject(data);
  if (!raw) return;
  const usage = plainObject(raw.usage);
  if (usage) {
    const completionTokens = Math.max(0, Math.trunc(Number(usage.completion_tokens || 0)));
    let totalTokens = Math.max(0, Math.trunc(Number(usage.total_tokens || 0)));
    if (totalTokens === 0) totalTokens = completionTokens;
    if (totalTokens > 0) {
      output.usage = { completion_tokens: completionTokens, total_tokens: totalTokens };
    }
  }
  const candidates = [];
  const taskObj = plainObject(raw.task);
  if (taskObj) {
    const taskResult = plainObject(taskObj.result);
    if (taskResult) candidates.push(taskResult);
    candidates.push(taskObj);
  }
  const resultObj = plainObject(raw.result);
  if (resultObj) candidates.push(resultObj);
  const outputObj = plainObject(raw.output);
  if (outputObj) candidates.push(outputObj);
  candidates.push(raw);

  for (const candidate of candidates) {
    if (!output.resolution && trimmed(candidate.resolution)) {
      output.resolution = trimmed(candidate.resolution);
    }
    if (!output.ratio) {
      const ratio = trimmed(candidate.ratio) || trimmed(candidate.aspect_ratio);
      if (ratio) output.ratio = ratio;
    }
    if (output.duration === undefined) {
      const dur = positiveDuration(candidate.duration) ?? positiveDuration(candidate.seconds);
      if (dur !== null) output.duration = dur;
    }
  }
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

function decodeMultipartRequest(body, modelHint, upstreamModelHint) {
  const req = {};
  const fields = body.fields || {};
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
  const files = body.files || [];
  const vdn = isVDNModel([modelHint, upstreamModelHint, req.model]);
  if (vdn) {
    const vdnFiles = {};
    for (const file of files) {
      let targetField = file.field;
      if (targetField === "input_reference") targetField = "first_frame";
      if (targetField !== "first_frame" && targetField !== "last_frame") {
        throw new Error("unexpected file field: " + file.field);
      }
      if (vdnFiles[targetField]) throw new Error(targetField + " must be provided once");
      vdnFiles[targetField] = { ref: file.ref, filename: file.filename };
    }
    if (Object.keys(vdnFiles).length > 0) {
      req.__vdnFiles = vdnFiles;
    }
    return req;
  }
  for (const file of files) {
    if (file.field !== "input_reference") throw new Error("unexpected file field: " + file.field);
  }
  if (files.length > 1) throw new Error("input_reference must be provided once");
  if (files.length === 1) {
    req.input_reference = { __fileRef: files[0].ref, encoding: "dataUrl" };
  }
  return req;
}

export const native = {
  createVideo: function (ctx) {
    if (!ctx.body || (ctx.body.kind !== "json" && ctx.body.kind !== "multipart")) {
      throw new Error("JSON or multipart body required");
    }
    let body;
    if (ctx.body.kind === "json") {
      body = plainObject(ctx.body.value);
      if (!body) throw new Error("request body must be an object");
    } else {
      const multipartModel = ctx.body.fields && Array.isArray(ctx.body.fields.model) ? ctx.body.fields.model[0] : "";
      if (!isVDNModel([multipartModel])) {
        throw new Error("JSON body required");
      }
      body = decodeMultipartRequest(ctx.body, multipartModel, multipartModel);
    }
    const model = trimmed(body.model);
    if (!model) throw new Error("model is required");
    const normalized = normalizeH3Request({ model: model, upstreamModel: model, requestBody: body });
    return {
      kind: "submit",
      model: model,
      action: normalized.action,
      requestBody: Object.assign({}, body, { model: model }),
    };
  },
  videoCreated: function (ctx, task) {
    const reqBody = ctx && ctx.body && plainObject(ctx.body.value);
    const formModel =
      ctx && ctx.body && ctx.body.kind === "multipart" && ctx.body.fields && Array.isArray(ctx.body.fields.model)
        ? ctx.body.fields.model[0]
        : "";
    const model = trimmed((ctx && ctx.model) || (reqBody && reqBody.model) || formModel);
    const output = {
      id: task.task_id,
      task_id: task.task_id,
      object: "video",
      status: "queued",
      progress: 0,
      created_at: Number(task.created_at || 0),
    };
    if (model) output.model = model;
    return output;
  },
  videoStatus: function (ctx, task) {
    const publicStatus = normalizePublicStatus(task.status);
    const output = {
      id: task.task_id,
      task_id: task.task_id,
      object: "video",
      status: publicStatus,
      progress: normalizePublicProgress(publicStatus, task.progress),
      created_at: Number(task.created_at || 0),
    };
    const model = trimmed(ctx && ctx.model);
    if (model) output.model = model;
    if (Number(task.updated_at || 0) > 0) output.updated_at = Number(task.updated_at);
    if (publicStatus === "succeeded") {
      const artifact = ctx && ctx.artifacts && ctx.artifacts.video;
      const signedUrl = trimmed(artifact && artifact.signedUrl);
      const artifactUrl = signedUrl || trimmed(artifact && artifact.url);
      if (artifactUrl) {
        output.content = { url: artifactUrl };
        const expiresAt = Number(artifact && artifact.expiresAt);
        if (signedUrl && Number.isFinite(expiresAt) && expiresAt > 0) {
          output.expires_at = Math.trunc(expiresAt);
        }
      }
    } else if (publicStatus === "failed") {
      output.error = { code: "task_failed", message: trimmed(task.fail_reason) };
    }
    applyPublicTaskMetadata(task.data, output);
    return output;
  },
  error: function (_ctx, error) {
    return { error: { code: error.code, message: error.message } };
  },
};

export function buildSubmitRequest(ctx) {
  const normalized = normalizeH3Request(ctx);
  if (normalized.vdn && !(ctx.upstream && ctx.upstream.kind === "new_api")) {
    return {
      url: apiBase(ctx) + "/videos",
      method: "POST",
      headers: {
        Accept: "application/json",
        Authorization: "Bearer " + ctx.apiKey,
      },
      bodyType: "multipart",
      parts: normalized.parts,
      action: normalized.action,
      rewriteModel: normalized.upstreamModel,
    };
  }
  const path = ctx.upstream && ctx.upstream.kind === "new_api" ? "/video/generations" : "/videos";
  return {
    url: apiBase(ctx) + path,
    method: "POST",
    headers: {
      Accept: "application/json",
      "Content-Type": "application/json",
      Authorization: "Bearer " + ctx.apiKey,
    },
    body: normalized.body,
    action: normalized.action,
    rewriteModel: normalized.body.model,
  };
}

export function parseSubmitResponse(_ctx, resp) {
  const body = plainObject(resp.body);
  const taskId = body ? trimmed(body.id || body.task_id) : "";
  if (!taskId) throw new Error("empty id from MoziaH3 upstream");
  return { taskId: taskId, taskData: body };
}

export function extractUsage(ctx) {
  const normalized = normalizeH3Request(ctx);
  if (ctx.usagePurpose === "billing_ratios") {
    return { duration: normalized.duration };
  }
  return {
    seconds: normalized.duration,
    input_images: normalized.inputImages,
    task: normalized.taskMode,
  };
}

export function extractUsageOnComplete(task, _result, body) {
  const data = plainObject(body) || plainObject(task && task.data);
  const dur = data ? (positiveDuration(data.seconds) ?? positiveDuration(data.duration)) : null;
  if (dur !== null) return { seconds: dur };
  return {};
}

export function buildQueryRequest(ctx) {
  const path = ctx.upstream && ctx.upstream.kind === "new_api" ? "/video/generations/" : "/videos/";
  return {
    url: apiBase(ctx) + path + encodeURIComponent(ctx.taskId),
    method: "GET",
    headers: { Accept: "application/json", Authorization: "Bearer " + ctx.apiKey },
  };
}

export function parseTaskResult(_ctx, body) {
  const obj = plainObject(body);
  if (!obj) throw new Error("MoziaH3 task response must be a JSON object");
  const rawStatus = trimmed(obj.status).toLowerCase();
  const out = {};
  const taskId = trimmed(obj.id || obj.task_id);
  if (taskId) out.taskId = taskId;
  if (typeof obj.progress === "number" && Number.isFinite(obj.progress)) {
    out.progress = Math.trunc(obj.progress) + "%";
  }

  if (rawStatus === "queued") {
    out.status = "QUEUED";
  } else if (["in_progress", "running", "conditioning", "generating", "waiting_decode", "decoding"].includes(rawStatus)) {
    out.status = "IN_PROGRESS";
  } else if (rawStatus === "completed" || rawStatus === "succeeded") {
    out.status = "SUCCESS";
  } else if (rawStatus === "failed" || rawStatus === "cancelled" || rawStatus === "canceled") {
    out.status = "FAILURE";
    const errObj = plainObject(obj.error);
    out.reason = (errObj && trimmed(errObj.message)) || rawStatus;
  } else {
    out.status = "UNKNOWN";
    out.reason = "unknown MoziaH3 task status: " + trimmed(obj.status);
  }
  return out;
}

export function listArtifacts(task) {
  return task.status === "SUCCESS" ? [{ key: "video", type: "video", mimeType: "video/mp4" }] : [];
}

export function buildContentRequest(ctx) {
  if (ctx.artifactKey !== "video") throw new Error("artifact_not_found");
  if (ctx.upstream && ctx.upstream.kind === "new_api") {
    return {
      url: String(ctx.baseUrl || "").replace(/\/+$/, "") + "/v1/videos/" + encodeURIComponent(ctx.upstreamTaskId) + "/content",
      method: ctx.clientRequest.method,
      headers: { Authorization: "Bearer " + ctx.apiKey },
    };
  }
  const data = plainObject(ctx.data);
  const downstreamContent = data ? plainObject(data.content) : null;
  if (downstreamContent && trimmed(downstreamContent.url)) {
    return { url: trimmed(downstreamContent.url), method: ctx.clientRequest.method, credentialless: true };
  }
  return {
    url: apiBase(ctx) + "/videos/" + encodeURIComponent(ctx.upstreamTaskId) + "/content",
    method: ctx.clientRequest.method,
    headers: { Authorization: "Bearer " + ctx.apiKey },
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
      else if (!isVDNModel([model, ctx.upstreamModel])) requestBody.duration = 5;
      for (const key of ["size", "ratio", "aspect_ratio", "resolution", "metadata"]) {
        if (req[key] !== undefined) requestBody[key] = req[key];
      }
      const normalized = normalizeH3Request({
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
        metadata: { vendor: "moziah3" },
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
        req = decodeMultipartRequest(ctx.body, ctx.model, ctx.upstreamModel);
      }
      const requestBody = Object.assign({}, req, { model: ctx.model });
      const normalized = normalizeH3Request({
        model: ctx.model,
        upstreamModel: ctx.upstreamModel || ctx.model,
        requestBody: requestBody,
      });
      return { kind: "submit", model: ctx.model, action: normalized.action, requestBody: requestBody };
    },
    render: function (_ctx, task) {
      const data = plainObject(task.data) || {};
      const output = { object: "video" };
      const dur = positiveDuration(data.seconds) ?? positiveDuration(data.duration);
      if (dur !== null) output.seconds = String(dur);
      if (task.status === "FAILURE") {
        output.error = { code: "video_generation_failed", message: task.fail_reason || "video generation failed" };
      }
      return output;
    },
  },
};
