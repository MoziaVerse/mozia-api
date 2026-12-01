export const meta = {
  apiVersion: 1,
  key: "matrix-tts",
  name: { en: "Matrix TTS", zh: "Matrix 自部署语音合成" },
  description: {
    en: "Self-hosted speech synthesis for Matrix TTS, VoxCPM2, and IndexTTS2",
    zh: "自部署语音合成（支持 Matrix TTS、VoxCPM2 与 IndexTTS2）",
  },
  version: "1.0.0",
  author: { name: "Mozia" },
  models: ["matrix-tts-v1", "matrix-tts-v1-hd", "matrix-tts-v1-test", "voxcpm2", "index-tts-v2"],
  relay: [
    {
      incoming_path: "/v1/audio/speech",
      upstream_path: "/v1/audio/speech",
      converter: "plugin",
    },
  ],
};

function trimmed(value) {
  return String(value == null ? "" : value).trim();
}

function plainObject(value) {
  return value && typeof value === "object" && !Array.isArray(value) ? value : null;
}

function headerValue(headers, targetName) {
  const map = plainObject(headers);
  if (!map) return "";
  const lower = targetName.toLowerCase();
  for (const key of Object.keys(map)) {
    if (key.toLowerCase() === lower && typeof map[key] === "string") {
      return trimmed(map[key]);
    }
  }
  return "";
}

function stripAudioDataUrl(value) {
  if (typeof value !== "string") return value;
  const match = /^data:audio\/[a-z0-9.+-]+;base64,([\s\S]+)$/i.exec(value.trim());
  return match ? match[1].trim() : value;
}

function parseErrorMessage(rawText, status) {
  const text = trimmed(rawText);
  if (text) {
    try {
      const parsed = JSON.parse(text);
      const obj = plainObject(parsed);
      if (obj) {
        if (typeof obj.error === "string" && trimmed(obj.error)) return trimmed(obj.error);
        const errObj = plainObject(obj.error);
        if (errObj && typeof errObj.message === "string" && trimmed(errObj.message)) {
          return trimmed(errObj.message);
        }
        if (typeof obj.detail === "string" && trimmed(obj.detail)) return trimmed(obj.detail);
        if (Array.isArray(obj.detail) && obj.detail.length > 0) {
          const messages = [];
          for (const item of obj.detail) {
            const entry = plainObject(item);
            if (!entry) continue;
            const msg = trimmed(entry.msg || entry.message);
            if (!msg) continue;
            const loc = Array.isArray(entry.loc) ? entry.loc.filter((part) => part !== "body").join(".") : "";
            messages.push(loc ? loc + ": " + msg : msg);
          }
          if (messages.length > 0) return messages.join("; ");
        }
        if (typeof obj.message === "string" && trimmed(obj.message)) return trimmed(obj.message);
      }
    } catch (e) {
      // Plain-text upstream error body.
    }
    return text.slice(0, 1024);
  }
  return "TTS upstream error (HTTP " + String(status || 500) + ")";
}

export function convertRequest(ctx, request) {
  const body = plainObject(request && request.body);
  if (!body) {
    throw new Error("JSON body required for /v1/audio/speech");
  }
  const model = trimmed((request && request.model) || body.model);
  if (!model) {
    throw new Error("model is required");
  }
  if (typeof body.input !== "string" || trimmed(body.input) === "") {
    throw new Error("input must not be empty");
  }

  const out = {};
  for (const key of Object.keys(body)) {
    if (body[key] === undefined) continue;
    // Go's AudioRequest serializes an omitted `voice` as `""`; omit empty voice
    // so IndexTTS2 / VoxCPM2 / Matrix TTS apply their model-level defaults cleanly.
    if (key === "voice" && trimmed(body.voice) === "") continue;
    out[key] = body[key];
  }
  out.model = model;

  if (model.toLowerCase().includes("voxcpm") && typeof out.ref_audio === "string") {
    out.ref_audio = stripAudioDataUrl(out.ref_audio);
  }

  return {
    body: out,
    contentType: "application/json",
    stream: false,
  };
}

export function convertResponse(ctx, response) {
  const status = Number(response && response.status) || 500;
  const contentType = headerValue(response && response.headers, "content-type");

  if (status < 200 || status >= 300) {
    return {
      error: {
        status: status >= 400 && status <= 599 ? status : 502,
        message: parseErrorMessage(response && response.body, status),
        type: status >= 500 ? "server_error" : "invalid_request_error",
      },
    };
  }

  if (typeof (response && response.bodyBase64) === "string") {
    return {
      bodyBase64: response.bodyBase64,
      contentType: contentType || "audio/wav",
    };
  }

  const rawBody = typeof (response && response.body) === "string" ? response.body : "";
  if (contentType.toLowerCase().startsWith("application/json")) {
    return {
      error: {
        status: 502,
        message: parseErrorMessage(rawBody, status),
        type: "upstream_error",
      },
    };
  }

  return {
    body: rawBody,
    contentType: contentType || "audio/wav",
  };
}

export function convertStreamEvent() {
  return {};
}
