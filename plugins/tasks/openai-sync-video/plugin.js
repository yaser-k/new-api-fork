// Video generation from an OpenAI-compatible upstream whose
// POST /v1/videos/generations answers synchronously with the finished video.
//
// The plugin claims no channel type: OpenAI channels (type 1) run the sora
// plugin, and a channel type belongs to one plugin. An administrator selects
// this plugin for a channel by binding it to a Task Plugin channel (type 61)
// whose Base URL and key are the upstream's, adds the upstream's models to it
// with the TaskPluginModels option, and lists each model's price keys in the
// channel's Models setting (see MODELS_FIELD below). Neither needs a new
// version of this file.
//
// The submission is the generation: its answer is the finished task, which is
// never polled. A client waits for it for submitDetach.afterSeconds and then
// gets the unfinished task, while the gateway goes on waiting. The upstream's
// video link and request id are kept in private plugin state, never in task
// data or a failure reason, and the video is served only through the
// gateway's content route.
//
// Some models answer with the file itself as base64, which the gateway never
// stores. An upstream that keeps its files is asked for them again at each
// download: see FILE_LOOKUP_PATH_FIELD below.

const RESOLUTIONS = ["360P", "480P", "540P", "720P", "768P", "1080P", "1440P", "2160P", "2K", "4K"];
const TIERS = ["STD", "PRO", "DRAFT"];
const MODIFIERS = ["AUDIO", "VIDEO_INPUT", "IMAGE_TO_VIDEO", "TEXT_TO_VIDEO", "VOICE_CONTROL", "JOB"];
// A key without parts, for a model with one price.
const DEFAULT_KEY = "DEFAULT";
// TEXT_TO_VIDEO needs no request member: a request that selects no option is
// text to video, so a model whose keys name that mode prices it so.
const TEXT_TO_VIDEO = "TEXT_TO_VIDEO";
const NONE = "NONE";
// The sizes a request may name instead of a resolution, width first, and the
// resolution each one is. The same sizes turned are the portrait shape. No
// other size is read as the nearest one: it would be billed as something the
// client did not ask for.
const SIZES = {
  "832x480": "480P",
  "848x480": "480P",
  "854x480": "480P",
  "1280x720": "720P",
  "1920x1080": "1080P",
  "2560x1440": "1440P",
  "3840x2160": "4K",
};
const PORTRAIT = "9:16";
// The host caps second facts at 3600.
const MAX_SECONDS = 3600;
const MAX_KEYS = 256;
// Request members the plugin reads itself; a model's price members are any
// other member names.
const BASE_FIELDS = ["model", "prompt", "resolution", "size", "duration", "seconds"];
// Responses envelope members the host owns or that change nothing upstream.
const RESPONSES_ENVELOPE = ["model", "input", "stream", "background", "store", "metadata", "user"];
const MODEL_ENTRY_FIELDS = ["keys", "members", "duration_required", "max_duration", "aspect_ratios"];

// MODELS_FIELD is the channel setting that holds each model's price keys:
//
//   {"<model>": {
//     "keys": ["480P", "720P", "720P+AUDIO"],
//     "members": {"AUDIO": "generate_audio=true"},
//     "duration_required": true,
//     "max_duration": 10,
//     "aspect_ratios": ["9:16"]
//   }}
//
// A key joins at most one part of each class with "+", in any order and
// letter case: a resolution (RESOLUTIONS), a tier (TIERS) and an option
// (MODIFIERS). DEFAULT is the key without parts. Every part but a resolution
// and TEXT_TO_VIDEO is selected by the request member members names for it:
// "name=value" (the member equals value, compared as text in any letter
// case), "name=*" (the member is present and not empty or false) or
// "name!=value" (the member is absent or differs from value). A key whose
// part has no member is rejected. The request members members names are
// forwarded upstream; any other member is rejected, as is a request whose
// parts select a key the model does not list.
//
// duration_required rejects a request without a duration before the upstream
// is called. A request without one otherwise reaches the upstream without a
// duration and reserves max_duration seconds, else the host's 3600, until the
// answer reports its length. max_duration also bounds a requested duration.
//
// A request may name a size instead of a resolution (SIZES). The upstream is
// sent the resolution alone, so a size needs a key with its resolution.
// aspect_ratios lists the shapes the upstream takes beside its own: with
// "9:16" a portrait size is sent as its resolution and aspect_ratio "9:16",
// and without it a portrait size is rejected.
//
// The prices themselves are the model's task expression over the facts below.
const MODELS_FIELD = {
  type: "object",
  format: "json",
  title: { en: "Models", zh: "模型" },
  description: {
    en: "Price keys of each model: {\"<model>\": {\"keys\": [\"480P\", \"720P+AUDIO\"], \"members\": {\"AUDIO\": \"generate_audio=true\"}, \"duration_required\": true, \"max_duration\": 10, \"aspect_ratios\": [\"9:16\"]}}. aspect_ratios with 9:16 accepts portrait sizes",
    zh: "每个模型的价格键：{\"<模型>\": {\"keys\": [\"480P\", \"720P+AUDIO\"], \"members\": {\"AUDIO\": \"generate_audio=true\"}, \"duration_required\": true, \"max_duration\": 10, \"aspect_ratios\": [\"9:16\"]}}。aspect_ratios 含 9:16 时接受竖屏尺寸",
  },
  examples: [{ "example-video-model": { keys: ["480P", "720P", "1080P"], duration_required: true } }],
};

// FILE_LOOKUP_PATH_FIELD and REQUEST_ID_HEADER_FIELD are the channel settings
// for an upstream that keeps the files it generated and answers
//
//   GET <base URL><path>   with the channel's key
//   {"files": [{"type": "video", "url": "<signed link>"}]}
//
// with a fresh link at each call. The request id is the request_id of the
// submit answer's body, else the value of the named response header. Without
// the path nothing is looked up: a finished video needs a link of its own,
// and an answer that carries the file alone fails.
const FILE_LOOKUP_PATH_FIELD = {
  type: "string",
  maxLength: 512,
  pattern: "^(/([^/{}#\\s][^{}#\\s]*)?\\{request_id\\}[^{}#\\s]*)?$",
  title: { en: "File lookup path", zh: "文件查询路径" },
  description: {
    en: "Path that lists the files of a finished request, with {request_id} once. Needed for models that answer with the file itself instead of a link",
    zh: "列出已完成请求文件的路径，须包含一次 {request_id}。模型直接返回文件而非链接时需要填写",
  },
  examples: ["/v1/generations/{request_id}"],
};
const REQUEST_ID_HEADER_FIELD = {
  type: "string",
  maxLength: 128,
  pattern: "^[A-Za-z0-9_-]*$",
  title: { en: "Request ID header", zh: "请求 ID 响应头" },
  description: {
    en: "Response header that carries the request ID, read when the answer's body has no request_id",
    zh: "携带请求 ID 的响应头，响应正文没有 request_id 时读取",
  },
  examples: ["x-request-id"],
};
const REQUEST_ID = "{request_id}";
const MAX_REQUEST_ID = 256;
// Words with which the upstream says that a request failed.
const FAILURE_WORDS = ["failed", "error", "cancelled", "canceled", "expired", "rejected"];
// Words with which it says that a video is finished.
const SUCCESS_WORDS = ["completed", "succeeded"];
// Members of a videos entry the plugin reads itself.
const VIDEO_FIELDS = ["url", "b64_video", "b64_json", "duration_seconds"];

function enumLabels(values, labels) {
  const result = {};
  for (const value of values) result[value] = labels[value] || { en: value, zh: value };
  return result;
}

const USAGE_SCHEMA = {
  // Billable seconds: the duration_seconds of the upstream's answer,
  // fraction included, else the requested duration.
  seconds: {
    type: "number",
    unit: "second",
    description: { en: "Video generation unit price", fa: "قیمت ساخت ویدئو", zh: "视频生成单价" },
  },
  // One video per request, for a price per request.
  videos: {
    type: "number",
    unit: "count",
    unitLabel: { en: "video", fa: "ویدئو", zh: "条", "zh-TW": "條" },
    description: { en: "Per-video generation unit price", fa: "قیمت هر ویدئو", zh: "按条视频生成单价" },
  },
  // The parts of the model's price key the request selects; NONE for a
  // class the key does not name.
  resolution: {
    enum: [NONE].concat(RESOLUTIONS),
    enumLabels: enumLabels([NONE].concat(RESOLUTIONS), { NONE: { en: "Any", fa: "همۀ وضوح‌ها", zh: "不限" } }),
    description: { en: "Output video resolution", fa: "وضوح ویدئو", zh: "输出视频分辨率" },
  },
  tier: {
    enum: [NONE].concat(TIERS),
    enumLabels: enumLabels([NONE].concat(TIERS), {
      NONE: { en: "Any", fa: "همۀ حالت‌ها", zh: "不限" },
      STD: { en: "Standard", fa: "استاندارد", zh: "标准" },
      PRO: { en: "Pro", fa: "Pro", zh: "专业" },
      DRAFT: { en: "Draft", fa: "پیش‌نویس", zh: "草稿" },
    }),
    description: { en: "Generation mode", fa: "حالت ساخت", zh: "生成模式" },
  },
  modifier: {
    enum: [NONE].concat(MODIFIERS),
    enumLabels: enumLabels([NONE].concat(MODIFIERS), {
      NONE: { en: "None", fa: "بدون گزینه", zh: "无" },
      AUDIO: { en: "With audio", fa: "با صدا", zh: "带音频" },
      VIDEO_INPUT: { en: "Video input", fa: "ورودی ویدئو", zh: "视频输入" },
      IMAGE_TO_VIDEO: { en: "Image to video", fa: "تصویر به ویدئو", zh: "图生视频" },
      TEXT_TO_VIDEO: { en: "Text to video", fa: "متن به ویدئو", zh: "文生视频" },
      VOICE_CONTROL: { en: "Voice control", fa: "کنترل صدا", zh: "语音控制" },
      JOB: { en: "Job", fa: "کار", zh: "任务" },
    }),
    description: { en: "Generation option", fa: "گزینۀ ساخت", zh: "生成选项" },
  },
};

export const meta = {
  apiVersion: 1,
  key: "openai-sync-video",
  name: "OpenAI-compatible synchronous video",
  icon: "text",
  description: {
    en: "Video generation from an OpenAI-compatible upstream that answers with the finished video",
    zh: "通过直接返回成片的 OpenAI 兼容上游生成视频",
  },
  version: "2.2.0",
  author: { name: "QuantumNous" },
  // An example: administrators add the upstream's models with the
  // TaskPluginModels option.
  models: ["example-video-model"],
  fetchMode: "per_task",
  // The submission is the generation, and the upstream bills it once it
  // starts: a failed attempt that was sent is never retried, except for the
  // answers below, with which the upstream refuses before any work.
  submitIdempotent: false,
  submitRetryStatuses: [500, 503],
  // A generation takes from seconds to many minutes, longer than a proxy in
  // front of the gateway keeps a silent request open.
  submitDetach: { afterSeconds: 10, timeoutSeconds: 900 },
  // An inline file can exceed the host's reply limit; the response headers
  // still say which stored file it is.
  submitOversizedReply: true,
  usageSchema: USAGE_SCHEMA,
  channelConfig: { type: "object", properties: { models: MODELS_FIELD, file_lookup_path: FILE_LOOKUP_PATH_FIELD, request_id_header: REQUEST_ID_HEADER_FIELD } },
  protocols: [{ name: "openai_responses", supports: ["stream", "sync", "background"] }, "openai_video"],
};

function trimmed(value) {
  return String(value === undefined || value === null ? "" : value).trim();
}

function isObject(value) {
  return !!value && typeof value === "object" && !Array.isArray(value);
}

function isScalar(value) {
  return typeof value === "string" || typeof value === "number" || typeof value === "boolean";
}

function present(value) {
  return value !== undefined && value !== null;
}

// plainSeconds reads a number of seconds: a finite JSON number, or a string
// holding a plain decimal such as "2" or "2.041666666666666667". Number()
// would also accept hex, exponents and blanks; those are not seconds.
function plainSeconds(value) {
  if (typeof value === "number") return Number.isFinite(value) ? value : NaN;
  if (typeof value === "string" && /^\d+(\.\d+)?$/.test(value.trim())) return Number(value.trim());
  return NaN;
}

function requestSeconds(value) {
  const seconds = plainSeconds(value);
  if (!Number.isFinite(seconds) || seconds <= 0 || seconds > MAX_SECONDS) throw new Error("duration must be a number of seconds between 0 and " + MAX_SECONDS);
  return seconds;
}

function canonicalResolution(value) {
  const resolution = trimmed(value).toUpperCase();
  if (!RESOLUTIONS.includes(resolution)) throw new Error("resolution " + trimmed(value) + " is not supported: use one of " + RESOLUTIONS.join(", "));
  return resolution;
}

// canonicalSize reads a size, one string of width and height, as SIZES
// writes it.
function canonicalSize(value) {
  const match = /^(\d+)x(\d+)$/i.exec(typeof value === "string" ? value : "");
  if (!match) throw new Error("size must be one string of the form <width>x<height>, such as 1280x720");
  return match[1] + "x" + match[2];
}

function turned(size) {
  return size.split("x").reverse().join("x");
}

// sizeResolution returns the resolution of a size of either shape, or "" for
// a size that is not in SIZES.
function sizeResolution(size) {
  return SIZES[size] || SIZES[turned(size)] || "";
}

// withoutLinks keeps upstream addresses out of a failure reason, which the
// client reads: every link, and the channel's host however it is written.
function withoutLinks(text, baseUrl) {
  let result = text.replace(/\b[a-z][a-z0-9+.-]*:\/\/[^\s"'<>]*/gi, "[link removed]");
  const host = /^[a-z][a-z0-9+.-]*:\/\/([^/:?#\s]+)/i.exec(trimmed(baseUrl));
  const lower = host ? host[1].toLowerCase() : "";
  let index = lower ? result.toLowerCase().indexOf(lower) : -1;
  while (index >= 0) {
    result = result.slice(0, index) + "[upstream]" + result.slice(index + lower.length);
    index = result.toLowerCase().indexOf(lower);
  }
  return result;
}

// normalizedRequest validates what decodeRequest can check without the
// channel's settings and returns the body the driver hooks read: duration
// for seconds, the resolution in capitals, a size with the resolution it is,
// and every other member as sent.
function normalizedRequest(model, req) {
  const prompt = trimmed(req.prompt);
  if (!prompt) throw new Error("prompt is required");
  if (present(req.seconds) && present(req.duration)) throw new Error("send duration or seconds, not both");
  const body = { model: model, prompt: prompt };
  if (present(req.resolution)) body.resolution = canonicalResolution(req.resolution);
  const duration = present(req.seconds) ? req.seconds : req.duration;
  if (present(duration)) body.duration = requestSeconds(duration);
  for (const name of Object.keys(req)) {
    if (BASE_FIELDS.includes(name) || !present(req[name])) continue;
    if (!isScalar(req[name])) throw new Error("field " + name + " is not supported by this upstream");
    body[name] = req[name];
  }
  if (present(req.size)) {
    body.size = canonicalSize(req.size);
    const resolution = sizeResolution(body.size);
    if (resolution && body.resolution && body.resolution !== resolution) throw new Error("size " + body.size + " is " + resolution + ", but resolution is " + body.resolution + ": send one of them, or the same resolution in both");
    if (resolution) body.resolution = resolution;
  }
  return body;
}

// parseKey reads a price key into its parts, or throws naming the key.
function parseKey(model, text) {
  const raw = trimmed(text);
  const parts = { resolution: "", tier: "", modifier: "" };
  if (raw.toUpperCase() === DEFAULT_KEY) return parts;
  for (const piece of raw.split("+")) {
    const part = piece.trim().toUpperCase();
    const kind = RESOLUTIONS.includes(part) ? "resolution" : TIERS.includes(part) ? "tier" : MODIFIERS.includes(part) ? "modifier" : "";
    if (!kind) throw new Error("model " + model + " price key " + raw + ": " + piece.trim() + " is not a resolution, tier or option this plugin prices");
    if (parts[kind]) throw new Error("model " + model + " price key " + raw + " names two parts of one kind");
    parts[kind] = part;
  }
  return parts;
}

function keyName(parts) {
  return [parts.resolution, parts.tier, parts.modifier].filter(Boolean).join("+") || DEFAULT_KEY;
}

// parseMember reads a members entry: name=value, name=* or name!=value.
function parseMember(model, part, text) {
  const match = /^\s*([A-Za-z_][A-Za-z0-9_.-]*)\s*(!=|=)\s*(\S(?:.*\S)?)\s*$/.exec(typeof text === "string" ? text : "");
  if (!match) throw new Error("model " + model + " member of " + part + " must read name=value, name=* or name!=value");
  if (BASE_FIELDS.includes(match[1])) throw new Error("model " + model + " member of " + part + " cannot be " + match[1]);
  if (match[2] === "!=" && match[3] === "*") throw new Error("model " + model + " member of " + part + " cannot read name!=*");
  return { name: match[1], negated: match[2] === "!=", value: match[3] };
}

function memberText(value) {
  return trimmed(value).toLowerCase();
}

function memberMatches(member, req) {
  const value = req[member.name];
  if (member.negated) return !present(value) || memberText(value) !== member.value.toLowerCase();
  if (!present(value)) return false;
  if (member.value === "*") return value !== false && trimmed(value) !== "" && memberText(value) !== "false";
  return memberText(value) === member.value.toLowerCase();
}

// modelEntry reads the channel's price keys of the upstream model, else of
// the client model when a channel mapping sends a name the setting does not
// list, and checks them.
function modelEntry(ctx) {
  const models = isObject(ctx.config) && isObject(ctx.config.models) ? ctx.config.models : {};
  let name = "";
  for (const candidate of [trimmed(ctx.upstreamModel), trimmed(ctx.model)]) {
    if (candidate && Object.prototype.hasOwnProperty.call(models, candidate)) {
      name = candidate;
      break;
    }
  }
  if (!name) throw new Error("model " + trimmed(ctx.model) + " has no price keys on this channel");
  const entry = models[name];
  if (!isObject(entry)) throw new Error("model " + name + " price keys must be an object");
  for (const field of Object.keys(entry)) {
    if (!MODEL_ENTRY_FIELDS.includes(field)) throw new Error("model " + name + " has unknown setting " + field + ": use " + MODEL_ENTRY_FIELDS.join(", "));
  }
  if (!Array.isArray(entry.keys) || !entry.keys.length || entry.keys.length > MAX_KEYS) throw new Error("model " + name + " keys must list 1 to " + MAX_KEYS + " price keys");
  const members = {};
  if (present(entry.members)) {
    if (!isObject(entry.members)) throw new Error("model " + name + " members must be an object from part to request member");
    for (const part of Object.keys(entry.members)) {
      const upper = part.trim().toUpperCase();
      if (!TIERS.includes(upper) && !MODIFIERS.includes(upper)) throw new Error("model " + name + " members: " + part + " is not a tier or option");
      if (members[upper]) throw new Error("model " + name + " members lists " + upper + " twice");
      members[upper] = parseMember(name, upper, entry.members[part]);
    }
  }
  const keys = [];
  const names = [];
  for (const text of entry.keys) {
    if (typeof text !== "string") throw new Error("model " + name + " price keys must be strings");
    const parts = parseKey(name, text);
    const key = keyName(parts);
    if (names.includes(key)) throw new Error("model " + name + " lists price key " + key + " twice");
    for (const part of [parts.tier, parts.modifier]) {
      if (part && part !== TEXT_TO_VIDEO && !members[part]) throw new Error("model " + name + " price key " + key + " needs the request member that selects " + part + " in members");
    }
    keys.push(parts);
    names.push(key);
  }
  // A text request selects K and K+TEXT_TO_VIDEO alike.
  if (!members[TEXT_TO_VIDEO]) {
    for (const parts of keys) {
      if (parts.modifier !== TEXT_TO_VIDEO) continue;
      const plain = keyName({ resolution: parts.resolution, tier: parts.tier, modifier: "" });
      if (names.includes(plain)) throw new Error("model " + name + " lists both " + plain + " and " + keyName(parts));
    }
  }
  if (present(entry.duration_required) && typeof entry.duration_required !== "boolean") throw new Error("model " + name + " duration_required must be a boolean");
  let maxDuration = MAX_SECONDS;
  if (present(entry.max_duration)) {
    maxDuration = plainSeconds(entry.max_duration);
    if (typeof entry.max_duration !== "number" || !(maxDuration > 0) || maxDuration > MAX_SECONDS) throw new Error("model " + name + " max_duration must be a number of seconds between 0 and " + MAX_SECONDS);
  }
  const ratios = present(entry.aspect_ratios) ? entry.aspect_ratios : [];
  if (!Array.isArray(ratios)) throw new Error("model " + name + " aspect_ratios must be a list");
  for (const ratio of ratios) {
    if (ratio !== PORTRAIT) throw new Error("model " + name + " aspect_ratios: " + trimmed(ratio) + " is not a shape this plugin sends: use " + PORTRAIT);
  }
  if (ratios.length && Object.keys(members).some((part) => members[part].name === "aspect_ratio")) throw new Error("model " + name + " has aspect_ratios and a member named aspect_ratio");
  return { name: name, keys: keys, names: names, members: members, durationRequired: entry.duration_required === true, maxDuration: maxDuration, portrait: ratios.length > 0 };
}

// selectedPart returns the part of a class whose request member matches, or
// "" when none does, and rejects a request that selects two.
function selectedPart(entry, req, parts) {
  const matched = parts.filter((part) => entry.members[part] && memberMatches(entry.members[part], req));
  if (matched.length > 1) throw new Error("the request selects both " + matched.join(" and ") + " of model " + entry.name);
  return matched.length ? matched[0] : "";
}

// rejectUnpricedValues rejects a value of a request member that names
// values (name=value) when it equals none of them: the upstream would read a
// value the gateway has no price for. The opposite of a name=true member,
// false, selects nothing and is accepted.
function rejectUnpricedValues(entry, req) {
  const values = {};
  const open = [];
  for (const part of Object.keys(entry.members)) {
    const member = entry.members[part];
    if (member.negated || member.value === "*") open.push(member.name);
    else (values[member.name] = values[member.name] || []).push(member.value.toLowerCase());
  }
  for (const name of Object.keys(values)) {
    if (open.includes(name) || !present(req[name])) continue;
    const value = memberText(req[name]);
    if (values[name].includes(value) || (value === "false" && values[name].includes("true"))) continue;
    throw new Error(name + " " + trimmed(req[name]) + " has no price for model " + entry.name + ": use " + values[name].join(" or "));
  }
}

// rejectUnpricedSize rejects a size whose resolution is not one of the priced
// resolutions, or whose shape the channel does not name for the model. It never
// falls back to another rate: a model without a rate for any size takes none.
function rejectUnpricedSize(entry, size, resolutions) {
  const landscape = Object.keys(SIZES).filter((name) => resolutions.includes(SIZES[name]));
  if (!landscape.length) throw new Error("field size is not supported by this upstream");
  if (!SIZES[size] && SIZES[turned(size)] && !entry.portrait) throw new Error("size " + size + " is not supported: this model takes landscape sizes: " + landscape.join(", "));
  const sizes = entry.portrait ? landscape.concat(landscape.map(turned)) : landscape;
  if (!sizes.includes(size)) throw new Error("size " + size + " is not supported: this model takes " + sizes.join(", "));
}

// plan checks a normalized request against the channel's price keys of its
// model and returns the upstream body, the facts and the duration rule.
function plan(ctx) {
  const req = isObject(ctx.requestBody) ? ctx.requestBody : {};
  const entry = modelEntry(ctx);
  const memberNames = Object.keys(entry.members).map((part) => entry.members[part].name);
  for (const name of Object.keys(req)) {
    if (!BASE_FIELDS.includes(name) && !memberNames.includes(name)) throw new Error("field " + name + " is not supported by this upstream");
  }
  rejectUnpricedValues(entry, req);
  const resolutions = [];
  for (const parts of entry.keys) if (parts.resolution && !resolutions.includes(parts.resolution)) resolutions.push(parts.resolution);
  if (present(req.size)) rejectUnpricedSize(entry, req.size, resolutions);
  let resolution = present(req.resolution) ? canonicalResolution(req.resolution) : "";
  if (resolutions.length) {
    if (!resolution && resolutions.length > 1) throw new Error("resolution is required: one of " + resolutions.join(", "));
    if (!resolution) resolution = resolutions[0];
    if (!resolutions.includes(resolution)) throw new Error("model " + entry.name + " has no price for resolution " + resolution + "; it has " + resolutions.join(", "));
  }
  const selected = {
    resolution: resolutions.length ? resolution : "",
    tier: selectedPart(entry, req, TIERS),
    modifier: selectedPart(entry, req, MODIFIERS),
  };
  const candidates = [selected];
  if (!selected.modifier && !entry.members[TEXT_TO_VIDEO]) candidates.push({ resolution: selected.resolution, tier: selected.tier, modifier: TEXT_TO_VIDEO });
  const parts = candidates.find((candidate) => entry.names.includes(keyName(candidate)));
  if (!parts) throw new Error("model " + entry.name + " has no price for " + keyName(selected) + "; it has " + entry.names.join(", "));

  if (!present(req.duration) && entry.durationRequired) throw new Error("duration is required for model " + entry.name);
  if (present(req.duration) && requestSeconds(req.duration) > entry.maxDuration) throw new Error("duration must not exceed " + entry.maxDuration + " seconds for model " + entry.name);

  const body = { model: trimmed(ctx.upstreamModel) || trimmed(ctx.model), prompt: trimmed(req.prompt) };
  if (resolution) body.resolution = resolution;
  if (present(req.size) && !SIZES[req.size]) body.aspect_ratio = PORTRAIT;
  if (present(req.duration)) body.duration = requestSeconds(req.duration);
  for (const name of Object.keys(req)) if (memberNames.includes(name)) body[name] = req[name];
  return {
    body: body,
    facts: {
      seconds: present(req.duration) ? body.duration : entry.maxDuration,
      videos: 1,
      resolution: parts.resolution || NONE,
      tier: parts.tier || NONE,
      modifier: parts.modifier || NONE,
    },
  };
}

function responsesPrompt(input) {
  if (typeof input === "string") return input;
  if (!Array.isArray(input)) throw new Error("input must be a string or array");
  const texts = [];
  for (const item of input) {
    if (typeof item === "string") {
      texts.push(item);
      continue;
    }
    if (!isObject(item)) continue;
    const content = item.content === undefined ? [item] : Array.isArray(item.content) ? item.content : [item.content];
    for (const part of content) {
      if (typeof part === "string") {
        texts.push(part);
        continue;
      }
      if (!isObject(part)) continue;
      if (["input_text", "text"].includes(part.type) && typeof part.text === "string") {
        texts.push(part.text);
        continue;
      }
      throw new Error("input part " + String(part.type || "") + " is not supported by this upstream");
    }
  }
  return texts.filter((text) => trimmed(text)).join("\n");
}

function videoArtifactText(ctx) {
  const artifact = ctx && ctx.artifacts && ctx.artifacts.video;
  const url = trimmed(artifact && artifact.url);
  if (!url) throw new Error("video artifact is unavailable");
  const escaped = url.replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
  return '<video controls src="' + escaped + '"></video>';
}

// answerSeconds reads the billed length of the finished video: the upstream
// reports duration_seconds as a number or as a decimal string and bills the
// fraction.
function answerSeconds(video) {
  const seconds = plainSeconds(video && video.duration_seconds);
  if (!Number.isFinite(seconds) || seconds <= 0) return 0;
  return Math.min(seconds, MAX_SECONDS);
}

// fileLookup reads the channel's lookup of stored files: null without one,
// and an error for a stored value the settings check would refuse.
function fileLookup(ctx) {
  const config = isObject(ctx.config) ? ctx.config : {};
  const path = trimmed(config.file_lookup_path);
  const header = trimmed(config.request_id_header);
  if (!/^[A-Za-z0-9_-]*$/.test(header)) throw new Error("the channel's file lookup request ID header is not a header name");
  if (!path) return null;
  const parts = path.split(REQUEST_ID);
  if (parts.length !== 2 || !/^\/(?!\/)/.test(path) || /[{}#\s]/.test(parts.join(""))) throw new Error("the channel's file lookup path must begin with / and hold " + REQUEST_ID + " once");
  return { path: path, header: header.toLowerCase() };
}

// requestID returns the id under which the upstream keeps the answer's files,
// or "" when the answer names none that can stand in a path.
function requestID(lookup, body, headers) {
  let id = trimmed(body.request_id);
  if (!id && lookup.header) {
    for (const name of Object.keys(isObject(headers) ? headers : {})) {
      if (name.toLowerCase() === lookup.header) id = trimmed(Array.isArray(headers[name]) ? headers[name][0] : headers[name]);
    }
  }
  return id.length <= MAX_REQUEST_ID && !/[\u0000-\u001f\u007f]/.test(id) && !/^\.*$/.test(id) ? id : "";
}

export function buildSubmitRequest(ctx) {
  // A lookup that cannot work is refused before the upstream bills a video.
  fileLookup(ctx);
  return {
    url: ctx.baseUrl + "/v1/videos/generations",
    method: "POST",
    headers: { Authorization: "Bearer " + ctx.apiKey, "Content-Type": "application/json" },
    body: plan(ctx).body,
  };
}

// parseSubmitResponse turns the synchronous answer into a terminal task. A 2xx
// answer without a finished video is a FAILURE, never an error: a failed
// parse would be retried on another channel and generate the video again. The
// file proves the video, not the status word, which differs between models. A
// file the client could not download later is a FAILURE too.
export function parseSubmitResponse(ctx, resp) {
  const body = isObject(resp.body) ? resp.body : {};
  const req = isObject(ctx.requestBody) ? ctx.requestBody : {};
  let lookup = null;
  try {
    lookup = fileLookup(ctx);
  } catch (error) {
    // buildSubmitRequest refuses such a setting; the answer still counts.
  }
  const storedID = lookup ? requestID(lookup, body, resp.headers) : "";
  const taskId = trimmed(body.id) || trimmed(body.request_id) || storedID || utils.uuid();
  const taskData = {};
  const resolution = trimmed(req.resolution);
  const video = Array.isArray(body.videos) && isObject(body.videos[0]) ? body.videos[0] : {};
  const dataURL = /^data:/i.test(trimmed(video.url));
  const url = dataURL ? "" : trimmed(video.url);
  const status = trimmed(body.status).toLowerCase();
  const inline = resp.bodyTooLarge === true || dataURL || !!trimmed(video.b64_video) || !!trimmed(video.b64_json);
  // A file under a member this plugin does not know is worth the lookup when
  // the upstream says the video is finished.
  const elsewhere = SUCCESS_WORDS.includes(status) && Object.keys(video).some((name) => !VIDEO_FIELDS.includes(name) && (isObject(video[name]) || (typeof video[name] === "string" && !!trimmed(video[name]))));
  const kept = !!url || (!!storedID && (inline || elsewhere));
  if (FAILURE_WORDS.includes(status) || !kept) {
    const message = isObject(body.error) ? trimmed(body.error.message) : "";
    taskData.status = status || "failed";
    if (resolution) taskData.resolution = resolution;
    let reason = "the upstream returned no finished video";
    if (message) {
      reason = withoutLinks(message, ctx.baseUrl);
      // An id of one to three characters says nothing and may be in any word.
      for (const id of [trimmed(body.id), trimmed(body.request_id), storedID]) if (id.length > 3) reason = reason.split(id).join("[id removed]");
    }
    else if (inline && !FAILURE_WORDS.includes(status)) reason = "the generated video file could not be kept";
    return { taskId: taskId, taskData: taskData, immediate: { status: "FAILURE", reason: reason } };
  }
  taskData.status = "completed";
  const requested = plainSeconds(req.duration);
  const seconds = answerSeconds(video) || (requested > 0 && requested <= MAX_SECONDS ? requested : 0);
  // Without either, the task settles on the seconds it reserved.
  if (seconds) taskData.seconds = seconds;
  if (resolution) taskData.resolution = resolution;
  const state = {};
  if (storedID) state.request_id = storedID;
  if (url) state.video_url = url;
  return {
    taskId: taskId,
    taskData: taskData,
    state: state,
    immediate: { status: "SUCCESS", progress: "100%" },
  };
}

export function extractUsage(ctx) {
  return plan(ctx).facts;
}

export function extractUsageOnComplete(task, taskResult, data) {
  const facts = {};
  const seconds = Number((data || {}).seconds);
  if (Number.isFinite(seconds) && seconds > 0) facts.seconds = Math.min(seconds, MAX_SECONDS);
  return facts;
}

// The submission's own answer finishes a task, so none is ever polled.
export function buildQueryRequest() {
  throw new Error("this upstream answers synchronously; there is no task to poll");
}

export function parseTaskResult() {
  return { status: "UNKNOWN", reason: "this upstream answers synchronously; there is no task to poll" };
}

export function listArtifacts(task) {
  return task.status === "SUCCESS" ? [{ key: "video", type: "video" }] : [];
}

// storedVideo asks the upstream for the link of a stored file: url, or how the
// file is unavailable.
function storedVideo(ctx, id) {
  let response;
  try {
    const lookup = fileLookup(ctx);
    if (!lookup) return { unavailable: "temporary" };
    // The id is the plugin's, so it is not a replacement pattern.
    const path = lookup.path.replace(REQUEST_ID, () => encodeURIComponent(id));
    response = utils.fetch({ url: ctx.baseUrl + path, method: "GET", headers: { Authorization: "Bearer " + ctx.apiKey } });
  } catch (error) {
    return { unavailable: "temporary" };
  }
  if (response.status === 404 || response.status === 410) return { unavailable: "gone" };
  const files = response.status === 200 && isObject(response.body) && Array.isArray(response.body.files) ? response.body.files : [];
  const file = files.find((entry) => isObject(entry) && trimmed(entry.type).toLowerCase() === "video");
  const url = trimmed(file && file.url);
  return /^https?:\/\/[^/]/i.test(url) ? { url: url } : { unavailable: "temporary" };
}

// A link needs no credential: it is either signed or served without the key,
// so the channel key goes to the lookup alone. A fresh link is signed for GET.
export function buildContentRequest(ctx) {
  if (ctx.artifactKey !== "video") throw new Error("artifact_not_found");
  const url = trimmed(ctx.state && ctx.state.video_url);
  const id = trimmed(ctx.state && ctx.state.request_id);
  if (!url && !id) throw new Error("artifact_not_found");
  if (id) {
    const stored = storedVideo(ctx, id);
    if (stored.url) return { url: stored.url, method: "GET", credentialless: true };
    if (!url) return stored;
  }
  return { url: url, method: ctx.clientRequest.method, credentialless: true };
}

function openAIVideo(task) {
  const statuses = { NOT_START: "queued", SUBMITTED: "queued", QUEUED: "queued", IN_PROGRESS: "in_progress", SUCCESS: "completed", FAILURE: "failed" };
  const data = isObject(task.data) ? task.data : {};
  const output = {
    id: task.task_id,
    object: "video",
    model: (task.properties || {}).origin_model_name || "",
    status: statuses[task.status] || "unknown",
    progress: task.status === "SUCCESS" ? 100 : 0,
    created_at: Number(task.created_at || 0),
  };
  if (typeof data.seconds === "number") output.seconds = String(data.seconds);
  if (typeof data.resolution === "string") output.resolution = data.resolution;
  if (task.status === "FAILURE") output.error = { code: "video_generation_failed", message: task.fail_reason || "The video generation task failed." };
  return output;
}

export const protocols = {
  openai_responses: {
    decodeRequest: function (ctx) {
      if (!ctx.body || ctx.body.kind !== "json") throw new Error("JSON body required");
      const req = ctx.body.value;
      if (!isObject(req)) throw new Error("request body must be an object");
      if (!trimmed(req.model)) throw new Error("model is required");
      if (req.input !== undefined && typeof req.input !== "string" && !Array.isArray(req.input)) throw new Error("input must be a string or array");
      const values = { prompt: req.input === undefined ? req.prompt : responsesPrompt(req.input) };
      for (const name of Object.keys(req)) if (!RESPONSES_ENVELOPE.includes(name) && name !== "prompt") values[name] = req[name];
      return { kind: "submit", model: ctx.model, action: "text_to_video", requestBody: normalizedRequest(ctx.model, values) };
    },
    renderEvents: function (ctx, task, previousState) {
      const status = String(task.status || "UNKNOWN").toUpperCase();
      const value = Number(String(task.progress || "").replace("%", ""));
      const progress = Number.isFinite(value) && value >= 0 && value <= 100 ? value : null;
      const state = { status: status, progress: progress };
      if (status === "SUCCESS") {
        const events = previousState && previousState.status === status ? [] : [{ type: "output", data: videoArtifactText(ctx) }];
        return { events: events, state: state, done: true };
      }
      if (status === "FAILURE")
        return { events: [{ type: "error", code: "task_failed", message: task.fail_reason || "task failed" }], state: state, done: true };
      if (previousState && previousState.status === status && previousState.progress === progress) return { events: [], state: state, done: false };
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
            content: [{ type: "output_text", text: videoArtifactText(ctx), annotations: [], logprobs: [] }],
          },
        ],
        metadata: { vendor: "openai-sync-video" },
      };
    },
  },
  openai_video: {
    decodeRequest: function (ctx) {
      if (!ctx.body || (ctx.body.kind !== "json" && ctx.body.kind !== "multipart")) throw new Error("JSON or multipart body required");
      let req;
      if (ctx.body.kind === "json") {
        if (!isObject(ctx.body.value)) throw new Error("JSON object required");
        req = ctx.body.value;
      } else {
        if ((ctx.body.files || []).length) throw new Error("file inputs are not supported by this upstream");
        req = {};
        const fields = ctx.body.fields || {};
        for (const name of Object.keys(fields)) {
          if (fields[name].length > 1) throw new Error(name + " must be provided once");
          req[name] = fields[name][0];
        }
      }
      return { kind: "submit", model: ctx.model, action: "text_to_video", requestBody: normalizedRequest(ctx.model, req) };
    },
    // The retrieve answer carries no link: the client downloads the video
    // from GET /v1/videos/{id}/content.
    render: function (ctx, task) {
      return openAIVideo(task);
    },
  },
};
