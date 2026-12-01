export const meta = {
  apiVersion: 1,
  key: "qwen-image",
  name: { en: "Qwen Image", zh: "Qwen Image" },
  description: {
    en: "Self-hosted SGLang Diffusion Qwen Image generation and editing",
    zh: "自部署 SGLang Diffusion Qwen Image 文生图与图片编辑",
  },
  version: "1.0.0",
  author: { name: "Mozia" },
  models: ["qwen/qwen-image", "qwen/qwen-image-edit", "Qwen-Image-2512", "Qwen-Image-Edit-2511"],
  fetchMode: "per_task",
  upstreams: ["vendor", "new_api"],
  usageSchema: {
    image_count: {
      type: "number",
      unit: "count",
      unitLabel: { en: "image", zh: "张", "zh-TW": "張" },
      description: { en: "Image generation unit price", zh: "图片生成单价" },
    },
    input_images: {
      type: "number",
      unit: "count",
      unitLabel: { en: "image", zh: "张", "zh-TW": "張" },
      description: { en: "Input image unit price", zh: "输入图片单价" },
    },
  },
  usageExamples: [
    { label: "1 image", facts: { image_count: 1, input_images: 0 } },
    { label: "Edit with 2 reference images", facts: { image_count: 1, input_images: 2 } },
  ],
  protocols: ["openai_image"],
};

const MAX_IMAGE_OUTPUTS = 128;
const MAX_EDIT_REFERENCE_IMAGES = 8;

const KNOWN_SCALAR_KEYS = [
  "model",
  "prompt",
  "n",
  "size",
  "quality",
  "response_format",
  "num_inference_steps",
  "guidance_scale",
  "true_cfg_scale",
  "seed",
  "negative_prompt",
  "stream",
  "watermark",
  "style",
  "user",
];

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

function isUrlFieldName(name) {
  return name === "url" || name === "url[]" || /^url\[\d+\]$/.test(name);
}

function isImageFieldName(name) {
  return name === "image" || name === "image[]" || /^image\[\d+\]$/.test(name);
}

function validateHttpUrl(rawUrl) {
  const value = trimmed(rawUrl);
  const match = /^https?:\/\/([^/\s?#]+)(?:[/?#].*)?$/i.exec(value);
  if (!match || !match[1]) {
    throw new Error("url must be an absolute HTTP(S) URL");
  }
  return value;
}

function parseStrictInteger(raw, fieldName) {
  if (typeof raw === "number") {
    if (!Number.isInteger(raw)) throw new Error("invalid " + fieldName + " value");
    return raw;
  }
  const text = trimmed(raw);
  if (!/^-?\d+$/.test(text)) throw new Error("invalid " + fieldName + " value");
  const parsed = Number(text);
  if (!Number.isSafeInteger(parsed)) throw new Error("invalid " + fieldName + " value");
  return parsed;
}

function parseStrictNumber(raw, fieldName) {
  if (typeof raw === "number") {
    if (!Number.isFinite(raw)) throw new Error("invalid " + fieldName + " value");
    return raw;
  }
  const text = trimmed(raw);
  if (!text) throw new Error("invalid " + fieldName + " value");
  const parsed = Number(text);
  if (!Number.isFinite(parsed)) throw new Error("invalid " + fieldName + " value");
  return parsed;
}

function parseStrictBoolean(raw, fieldName) {
  if (typeof raw === "boolean") return raw;
  const text = trimmed(raw).toLowerCase();
  if (text === "true" || text === "1") return true;
  if (text === "false" || text === "0") return false;
  throw new Error("invalid " + fieldName + " value");
}

function collectJsonUrls(value) {
  if (value === undefined || value === null) return [];
  const items = Array.isArray(value) ? value : [value];
  const urls = [];
  for (const item of items) {
    if (typeof item !== "string") throw new Error("url must be an absolute HTTP(S) URL");
    const text = trimmed(item);
    if (!text) continue;
    urls.push(validateHttpUrl(text));
  }
  return urls;
}

function normalizeImageIntent(ctx) {
  const model = trimmed(ctx && ctx.model);
  if (!model) throw new Error("model is required");
  const isEdit = trimmed(ctx && ctx.operation) === "edit";

  const normalized = { model: model };
  const extraFields = {};
  const urls = [];
  const imageRefs = [];
  let maskRef = "";

  if (ctx.body && ctx.body.kind === "json") {
    const raw = plainObject(ctx.body.value);
    if (!raw) throw new Error("request body must be an object");

    const prompt = trimmed(raw.prompt);
    if (!prompt) throw new Error("prompt is required");
    normalized.prompt = prompt;

    if (raw.stream !== undefined && raw.stream !== null) {
      if (typeof raw.stream !== "boolean") throw new Error("invalid stream value");
      if (raw.stream) {
        throw new Error("stream is not supported; the complete image response is returned once all images are generated");
      }
    }

    if (raw.n !== undefined && raw.n !== null) {
      const n = parseStrictInteger(raw.n, "n");
      if (n <= 0 || n > MAX_IMAGE_OUTPUTS) {
        throw new Error("n must be between 1 and " + MAX_IMAGE_OUTPUTS);
      }
      normalized.n = n;
    } else {
      normalized.n = 1;
    }

    if (raw.size !== undefined && raw.size !== null && trimmed(raw.size) !== "") {
      normalized.size = trimmed(raw.size);
    }
    if (raw.quality !== undefined && raw.quality !== null && trimmed(raw.quality) !== "") {
      normalized.quality = trimmed(raw.quality);
    }
    if (raw.response_format !== undefined && raw.response_format !== null && trimmed(raw.response_format) !== "") {
      const format = trimmed(raw.response_format);
      if (format !== "b64_json" && format !== "url") {
        throw new Error("response_format must be url or b64_json");
      }
      normalized.response_format = format;
    }

    if (raw.num_inference_steps !== undefined && raw.num_inference_steps !== null) {
      const steps = parseStrictInteger(raw.num_inference_steps, "num_inference_steps");
      if (steps < 0) throw new Error("invalid num_inference_steps value");
      normalized.num_inference_steps = steps;
    }
    if (raw.guidance_scale !== undefined && raw.guidance_scale !== null) {
      normalized.guidance_scale = parseStrictNumber(raw.guidance_scale, "guidance_scale");
    }
    if (raw.true_cfg_scale !== undefined && raw.true_cfg_scale !== null) {
      normalized.true_cfg_scale = parseStrictNumber(raw.true_cfg_scale, "true_cfg_scale");
    }
    if (raw.seed !== undefined && raw.seed !== null) {
      normalized.seed = parseStrictInteger(raw.seed, "seed");
    }
    if (Object.prototype.hasOwnProperty.call(raw, "negative_prompt") && raw.negative_prompt !== undefined && raw.negative_prompt !== null) {
      if (typeof raw.negative_prompt !== "string") throw new Error("negative_prompt must be a string");
      normalized.negative_prompt = raw.negative_prompt;
    }
    if (raw.watermark !== undefined && raw.watermark !== null) {
      normalized.watermark = parseStrictBoolean(raw.watermark, "watermark");
    }
    if (raw.style !== undefined && raw.style !== null) {
      normalized.style = raw.style;
    }
    if (raw.user !== undefined && raw.user !== null) {
      normalized.user = raw.user;
    }

    if (isEdit) {
      for (const u of collectJsonUrls(raw.url)) urls.push(u);
      for (const u of collectJsonUrls(raw.image)) urls.push(u);
    }

    for (const key of Object.keys(raw)) {
      if (KNOWN_SCALAR_KEYS.includes(key) || key === "url" || key === "image" || key === "mask") continue;
      if (raw[key] !== undefined) extraFields[key] = raw[key];
    }
  } else if (ctx.body && ctx.body.kind === "multipart") {
    const fields = ctx.body.fields || {};
    const singleValue = function (name) {
      if (!Object.prototype.hasOwnProperty.call(fields, name)) return undefined;
      const list = fields[name] || [];
      if (list.length > 1) throw new Error(name + " must be provided once");
      return list.length === 1 ? list[0] : "";
    };

    const prompt = trimmed(singleValue("prompt"));
    if (!prompt) throw new Error("prompt is required");
    normalized.prompt = prompt;

    const rawStream = singleValue("stream");
    if (rawStream !== undefined && trimmed(rawStream) !== "") {
      const stream = parseStrictBoolean(rawStream, "stream");
      if (stream) {
        throw new Error("stream is not supported; the complete image response is returned once all images are generated");
      }
    }

    const rawN = singleValue("n");
    if (rawN !== undefined && trimmed(rawN) !== "") {
      const n = parseStrictInteger(rawN, "n");
      if (n <= 0 || n > MAX_IMAGE_OUTPUTS) {
        throw new Error("n must be between 1 and " + MAX_IMAGE_OUTPUTS);
      }
      normalized.n = n;
    } else {
      normalized.n = 1;
    }

    const size = singleValue("size");
    if (size !== undefined && trimmed(size) !== "") normalized.size = trimmed(size);

    const quality = singleValue("quality");
    if (quality !== undefined && trimmed(quality) !== "") normalized.quality = trimmed(quality);

    const responseFormat = singleValue("response_format");
    if (responseFormat !== undefined && trimmed(responseFormat) !== "") {
      const format = trimmed(responseFormat);
      if (format !== "b64_json" && format !== "url") {
        throw new Error("response_format must be url or b64_json");
      }
      normalized.response_format = format;
    }

    const rawSteps = singleValue("num_inference_steps");
    if (rawSteps !== undefined && trimmed(rawSteps) !== "") {
      const steps = parseStrictInteger(rawSteps, "num_inference_steps");
      if (steps < 0) throw new Error("invalid num_inference_steps value");
      normalized.num_inference_steps = steps;
    }

    const rawGuidance = singleValue("guidance_scale");
    if (rawGuidance !== undefined && trimmed(rawGuidance) !== "") {
      normalized.guidance_scale = parseStrictNumber(rawGuidance, "guidance_scale");
    }

    const rawTrueCfg = singleValue("true_cfg_scale");
    if (rawTrueCfg !== undefined && trimmed(rawTrueCfg) !== "") {
      normalized.true_cfg_scale = parseStrictNumber(rawTrueCfg, "true_cfg_scale");
    }

    const rawSeed = singleValue("seed");
    if (rawSeed !== undefined && trimmed(rawSeed) !== "") {
      normalized.seed = parseStrictInteger(rawSeed, "seed");
    }

    if (Object.prototype.hasOwnProperty.call(fields, "negative_prompt")) {
      const neg = singleValue("negative_prompt");
      normalized.negative_prompt = neg == null ? "" : String(neg);
    }

    const rawWatermark = singleValue("watermark");
    if (rawWatermark !== undefined && trimmed(rawWatermark) !== "") {
      normalized.watermark = parseStrictBoolean(rawWatermark, "watermark");
    }

    const style = singleValue("style");
    if (style !== undefined && trimmed(style) !== "") normalized.style = trimmed(style);

    const user = singleValue("user");
    if (user !== undefined && trimmed(user) !== "") normalized.user = trimmed(user);

    for (const fieldName of Object.keys(fields)) {
      if (isUrlFieldName(fieldName)) {
        for (const entry of fields[fieldName] || []) {
          const text = trimmed(entry);
          if (!text) continue;
          urls.push(validateHttpUrl(text));
        }
        continue;
      }
      if (KNOWN_SCALAR_KEYS.includes(fieldName) || isImageFieldName(fieldName) || fieldName === "mask") {
        continue;
      }
      const values = fields[fieldName] || [];
      if (values.length === 1) extraFields[fieldName] = values[0];
      else if (values.length > 1) extraFields[fieldName] = values.slice();
    }

    for (const file of ctx.body.files || []) {
      if (isImageFieldName(file.field)) {
        imageRefs.push(file.ref);
      } else if (file.field === "mask") {
        if (maskRef) throw new Error("mask must be provided once");
        maskRef = file.ref;
      } else {
        throw new Error(file.field + " is not supported");
      }
    }
  } else {
    throw new Error("JSON or multipart body required");
  }

  if (Object.keys(extraFields).length > 0) {
    normalized.extraFields = extraFields;
  }

  if (isEdit) {
    const totalRefs = imageRefs.length + urls.length;
    if (totalRefs === 0) {
      throw new Error("image or url is required");
    }
    if (totalRefs > MAX_EDIT_REFERENCE_IMAGES) {
      throw new Error("at most " + MAX_EDIT_REFERENCE_IMAGES + " reference images are supported");
    }
    if (urls.length > 0) normalized.urls = urls;
    if (imageRefs.length > 0) normalized.imageRefs = imageRefs;
    if (maskRef) normalized.maskRef = maskRef;
  }

  return {
    kind: "submit",
    model: model,
    action: isEdit ? "image_to_image" : "text_to_image",
    requestBody: normalized,
  };
}

function countDeliveredImages(body) {
  const obj = plainObject(body);
  if (!obj || !Array.isArray(obj.data)) return 0;
  let count = 0;
  for (const item of obj.data) {
    const entry = plainObject(item);
    if (!entry) continue;
    if ((typeof entry.b64_json === "string" && entry.b64_json.length > 0) || (typeof entry.url === "string" && trimmed(entry.url).length > 0)) {
      count++;
    }
  }
  return count;
}

function extractFailureMessage(body, fallback) {
  const obj = plainObject(body);
  if (obj) {
    if (typeof obj.error === "string" && trimmed(obj.error)) return trimmed(obj.error);
    const errObj = plainObject(obj.error);
    if (errObj && typeof errObj.message === "string" && trimmed(errObj.message)) return trimmed(errObj.message);
    if (typeof obj.detail === "string" && trimmed(obj.detail)) return trimmed(obj.detail);
    if (typeof obj.message === "string" && trimmed(obj.message)) return trimmed(obj.message);
  }
  return fallback;
}

export function buildSubmitRequest(ctx) {
  const base = apiBase(ctx);
  const req = plainObject(ctx.requestBody) || {};
  const upstreamModel = trimmed(ctx.upstreamModel || ctx.model || req.model);
  if (!upstreamModel) throw new Error("model is required");
  const prompt = trimmed(req.prompt);
  if (!prompt) throw new Error("prompt is required");

  const headers = { Accept: "application/json" };
  if (trimmed(ctx.authHeader)) {
    const h = trimmed(ctx.authHeader);
    headers.Authorization = /^bearer\s+/i.test(h) ? h : "Bearer " + h;
  } else if (trimmed(ctx.apiKey)) {
    headers.Authorization = "Bearer " + trimmed(ctx.apiKey);
  }

  if (ctx.action === "image_to_image") {
    const parts = [
      { name: "model", value: upstreamModel },
      { name: "prompt", value: prompt },
      { name: "n", value: String(req.n || 1) },
    ];
    for (const key of [
      "size",
      "quality",
      "response_format",
      "num_inference_steps",
      "guidance_scale",
      "true_cfg_scale",
      "seed",
      "negative_prompt",
      "watermark",
      "style",
      "user",
    ]) {
      if (Object.prototype.hasOwnProperty.call(req, key) && req[key] !== undefined && req[key] !== null) {
        parts.push({
          name: key,
          value: typeof req[key] === "object" ? JSON.stringify(req[key]) : String(req[key]),
        });
      }
    }
    const extraFields = plainObject(req.extraFields);
    if (extraFields) {
      for (const key of Object.keys(extraFields)) {
        const val = extraFields[key];
        if (val === undefined || val === null) continue;
        if (Array.isArray(val)) {
          for (const item of val) {
            parts.push({ name: key, value: typeof item === "object" ? JSON.stringify(item) : String(item) });
          }
        } else {
          parts.push({ name: key, value: typeof val === "object" ? JSON.stringify(val) : String(val) });
        }
      }
    }
    for (const u of req.urls || []) {
      parts.push({ name: "url", value: String(u) });
    }
    for (const ref of req.imageRefs || []) {
      parts.push({ name: "image", fileRef: ref });
    }
    if (req.maskRef) {
      parts.push({ name: "mask", fileRef: req.maskRef });
    }
    return {
      url: base + "/images/edits",
      method: "POST",
      headers: headers,
      bodyType: "multipart",
      parts: parts,
    };
  }

  const payload = {};
  const extraFields = plainObject(req.extraFields);
  if (extraFields) {
    for (const key of Object.keys(extraFields)) {
      if (extraFields[key] !== undefined) payload[key] = extraFields[key];
    }
  }
  payload.model = upstreamModel;
  payload.prompt = prompt;
  payload.n = req.n || 1;
  for (const key of [
    "size",
    "quality",
    "response_format",
    "num_inference_steps",
    "guidance_scale",
    "true_cfg_scale",
    "seed",
    "negative_prompt",
    "watermark",
    "style",
    "user",
  ]) {
    if (Object.prototype.hasOwnProperty.call(req, key) && req[key] !== undefined && req[key] !== null) {
      payload[key] = req[key];
    }
  }

  headers["Content-Type"] = "application/json";
  return {
    url: base + "/images/generations",
    method: "POST",
    headers: headers,
    body: payload,
  };
}

export function parseSubmitResponse(ctx, response) {
  const body = plainObject(response && response.body);
  if (!body) {
    throw new Error("qwen-image upstream response must be a JSON object");
  }
  if (body.error !== undefined && body.error !== null) {
    return {
      taskId: trimmed(ctx && ctx.publicTaskId) || "qwen-image-failed",
      taskData: body,
      immediate: {
        status: "FAILURE",
        reason: extractFailureMessage(body, "qwen-image generation failed"),
      },
    };
  }
  if (Array.isArray(body.data)) {
    const count = countDeliveredImages(body);
    if (count === 0) {
      return {
        taskId: trimmed(ctx && ctx.publicTaskId) || "qwen-image-empty",
        taskData: body,
        immediate: {
          status: "FAILURE",
          reason: "qwen-image upstream returned no image data",
        },
      };
    }
    return {
      taskId: trimmed(ctx && ctx.publicTaskId) || "qwen-image-sync",
      taskData: body,
      immediate: { status: "SUCCESS" },
    };
  }
  const taskId = trimmed(body.task_id || body.id);
  if (!taskId) {
    throw new Error("qwen-image response missing image data or task_id");
  }
  return { taskId: taskId, taskData: body };
}

export function buildQueryRequest(ctx) {
  const taskId = trimmed(ctx && ctx.taskId);
  if (!taskId) throw new Error("taskId is required");
  const headers = { Accept: "application/json" };
  if (trimmed(ctx.authHeader)) {
    const h = trimmed(ctx.authHeader);
    headers.Authorization = /^bearer\s+/i.test(h) ? h : "Bearer " + h;
  } else if (trimmed(ctx.apiKey)) {
    headers.Authorization = "Bearer " + trimmed(ctx.apiKey);
  }
  return {
    url: apiBase(ctx) + "/tasks/" + encodeURIComponent(taskId),
    method: "GET",
    headers: headers,
  };
}

export function parseTaskResult(ctx, body) {
  const obj = plainObject(body);
  if (!obj) throw new Error("qwen-image task status must be a JSON object");
  if (Array.isArray(obj.data) && countDeliveredImages(obj) > 0) {
    return { status: "SUCCESS", progress: "100%" };
  }
  const status = trimmed(obj.status).toLowerCase();
  if (status === "pending" || status === "submitted") return { status: "SUBMITTED" };
  if (status === "queued") return { status: "QUEUED" };
  if (status === "running" || status === "processing" || status === "in_progress") {
    return { status: "IN_PROGRESS" };
  }
  if (status === "succeeded" || status === "completed" || status === "success") {
    return { status: "SUCCESS", progress: "100%" };
  }
  if (status === "failed" || status === "error" || status === "cancelled" || status === "canceled" || status === "expired") {
    return {
      status: "FAILURE",
      progress: "100%",
      reason: extractFailureMessage(obj, "qwen-image task " + status),
    };
  }
  return { status: "UNKNOWN", reason: "unknown qwen-image task status: " + trimmed(obj.status) };
}

export function extractUsage(ctx) {
  const req = plainObject(ctx && ctx.requestBody) || {};
  const n = Number.isInteger(req.n) && req.n > 0 ? Math.min(req.n, MAX_IMAGE_OUTPUTS) : 1;
  if (ctx && ctx.usagePurpose === "billing_ratios") {
    return { image_count: n };
  }
  const inputImages = (Array.isArray(req.urls) ? req.urls.length : 0) + (Array.isArray(req.imageRefs) ? req.imageRefs.length : 0);
  return { image_count: n, input_images: Math.min(inputImages, MAX_IMAGE_OUTPUTS) };
}

export function extractUsageOnSubmit(ctx, body) {
  const count = countDeliveredImages(body);
  return count > 0 ? { image_count: count } : {};
}

export function extractUsageOnComplete(ctx, taskResult, body) {
  const count = countDeliveredImages(body);
  return count > 0 ? { image_count: count } : {};
}

export const protocols = {
  openai_image: {
    decodeRequest: function (ctx) {
      return normalizeImageIntent(ctx);
    },
    render: function (ctx, task) {
      const raw = plainObject(task && task.data) || {};
      const items = Array.isArray(raw.data) ? raw.data : [];
      const data = [];
      for (const rawItem of items) {
        const item = plainObject(rawItem);
        if (!item) continue;
        const entry = {};
        if (typeof item.b64_json === "string" && item.b64_json.length > 0) {
          entry.b64_json = item.b64_json;
        }
        if (typeof item.url === "string" && trimmed(item.url).length > 0) {
          entry.url = trimmed(item.url);
        }
        if (typeof item.revised_prompt === "string") {
          entry.revised_prompt = item.revised_prompt;
        }
        if (entry.b64_json || entry.url) {
          data.push(entry);
        }
      }
      const created = Number.isInteger(raw.created) && raw.created > 0 ? raw.created : task.created_at;
      return { created: created, data: data };
    },
  },
};
