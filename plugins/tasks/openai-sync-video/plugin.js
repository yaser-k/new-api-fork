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
// The submission is the generation: a finished answer becomes a SUCCESS task
// at once and is never polled. The upstream's video link is kept in private
// plugin state, never in task data or a failure reason, and the video is
// served only through the gateway's content route.

const RESOLUTIONS = ["360P", "480P", "540P", "720P", "768P", "1080P", "1440P", "2160P", "2K", "4K"];
const TIERS = ["STD", "PRO", "DRAFT"];
const MODIFIERS = ["AUDIO", "VIDEO_INPUT", "IMAGE_TO_VIDEO", "TEXT_TO_VIDEO", "VOICE_CONTROL", "JOB"];
// A key without parts, for a model with one price.
const DEFAULT_KEY = "DEFAULT";
// TEXT_TO_VIDEO needs no request member: a request that selects no option is
// text to video, so a model whose keys name that mode prices it so.
const TEXT_TO_VIDEO = "TEXT_TO_VIDEO";
const NONE = "NONE";
// The host caps second facts at 3600.
const MAX_SECONDS = 3600;
const MAX_KEYS = 256;
// Request members the plugin reads itself; a model's price members are any
// other member names.
const BASE_FIELDS = ["model", "prompt", "resolution", "duration", "seconds"];
// Responses envelope members the host owns or that change nothing upstream.
const RESPONSES_ENVELOPE = ["model", "input", "stream", "background", "store", "metadata", "user"];
const MODEL_ENTRY_FIELDS = ["keys", "members", "duration_required", "max_duration"];

// MODELS_FIELD is the channel setting that holds each model's price keys:
//
//   {"<model>": {
//     "keys": ["480P", "720P", "720P+AUDIO"],
//     "members": {"AUDIO": "generate_audio=true"},
//     "duration_required": true,
//     "max_duration": 10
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
// The prices themselves are the model's task expression over the facts below.
const MODELS_FIELD = {
  type: "object",
  format: "json",
  title: { en: "Models", zh: "模型" },
  description: {
    en: "Price keys of each model: {\"<model>\": {\"keys\": [\"480P\", \"720P+AUDIO\"], \"members\": {\"AUDIO\": \"generate_audio=true\"}, \"duration_required\": true, \"max_duration\": 10}}",
    zh: "每个模型的价格键：{\"<模型>\": {\"keys\": [\"480P\", \"720P+AUDIO\"], \"members\": {\"AUDIO\": \"generate_audio=true\"}, \"duration_required\": true, \"max_duration\": 10}}",
  },
  examples: [{ "example-video-model": { keys: ["480P", "720P", "1080P"], duration_required: true } }],
};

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
    description: { en: "Video generation unit price", zh: "视频生成单价" },
  },
  // One video per request, for a price per request.
  videos: {
    type: "number",
    unit: "count",
    unitLabel: { en: "video", zh: "条", "zh-TW": "條" },
    description: { en: "Per-video generation unit price", zh: "按条视频生成单价" },
  },
  // The parts of the model's price key the request selects; NONE for a
  // class the key does not name.
  resolution: {
    enum: [NONE].concat(RESOLUTIONS),
    enumLabels: enumLabels([NONE].concat(RESOLUTIONS), { NONE: { en: "Any", zh: "不限" } }),
    description: { en: "Output video resolution", zh: "输出视频分辨率" },
  },
  tier: {
    enum: [NONE].concat(TIERS),
    enumLabels: enumLabels([NONE].concat(TIERS), {
      NONE: { en: "Any", zh: "不限" },
      STD: { en: "Standard", zh: "标准" },
      PRO: { en: "Pro", zh: "专业" },
      DRAFT: { en: "Draft", zh: "草稿" },
    }),
    description: { en: "Generation mode", zh: "生成模式" },
  },
  modifier: {
    enum: [NONE].concat(MODIFIERS),
    enumLabels: enumLabels([NONE].concat(MODIFIERS), {
      NONE: { en: "None", zh: "无" },
      AUDIO: { en: "With audio", zh: "带音频" },
      VIDEO_INPUT: { en: "Video input", zh: "视频输入" },
      IMAGE_TO_VIDEO: { en: "Image to video", zh: "图生视频" },
      TEXT_TO_VIDEO: { en: "Text to video", zh: "文生视频" },
      VOICE_CONTROL: { en: "Voice control", zh: "语音控制" },
      JOB: { en: "Job", zh: "任务" },
    }),
    description: { en: "Generation option", zh: "生成选项" },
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
  version: "2.0.0",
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
  usageSchema: USAGE_SCHEMA,
  channelConfig: { type: "object", properties: { models: MODELS_FIELD } },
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
// for seconds, the resolution in capitals, and every other member as sent.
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
  return { name: name, keys: keys, names: names, members: members, durationRequired: entry.duration_required === true, maxDuration: maxDuration };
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

export function buildSubmitRequest(ctx) {
  return {
    url: ctx.baseUrl + "/v1/videos/generations",
    method: "POST",
    headers: { Authorization: "Bearer " + ctx.apiKey, "Content-Type": "application/json" },
    body: plan(ctx).body,
  };
}

// parseSubmitResponse turns the synchronous answer into a terminal task. A 2xx
// answer without a finished video is a FAILURE, never an error: a failed
// parse would be retried on another channel and generate the video again. It
// reads the request the decoder normalized, never the channel's settings.
export function parseSubmitResponse(ctx, resp) {
  const body = isObject(resp.body) ? resp.body : {};
  const taskId = trimmed(body.id) || trimmed(body.request_id) || utils.uuid();
  const req = isObject(ctx.requestBody) ? ctx.requestBody : {};
  const taskData = {};
  const resolution = trimmed(req.resolution);
  const video = Array.isArray(body.videos) ? body.videos[0] : null;
  const url = trimmed(video && video.url);
  const status = trimmed(body.status).toLowerCase();
  if (status !== "completed" || !url) {
    const message = isObject(body.error) ? trimmed(body.error.message) : "";
    taskData.status = status || "failed";
    if (resolution) taskData.resolution = resolution;
    return { taskId: taskId, taskData: taskData, immediate: { status: "FAILURE", reason: message ? withoutLinks(message, ctx.baseUrl) : "the upstream returned no finished video" } };
  }
  taskData.status = "completed";
  const requested = plainSeconds(req.duration);
  const seconds = answerSeconds(video) || (requested > 0 && requested <= MAX_SECONDS ? requested : 0);
  // Without either, the task settles on the seconds it reserved.
  if (seconds) taskData.seconds = seconds;
  if (resolution) taskData.resolution = resolution;
  return {
    taskId: taskId,
    taskData: taskData,
    state: { video_url: url },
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

// Tasks finish at submission and are never polled.
export function buildQueryRequest() {
  throw new Error("this upstream answers synchronously; there is no task to poll");
}

export function parseTaskResult() {
  return { status: "UNKNOWN", reason: "this upstream answers synchronously; there is no task to poll" };
}

export function listArtifacts(task) {
  return task.status === "SUCCESS" ? [{ key: "video", type: "video" }] : [];
}

// The upstream's link needs no credential: it is either signed or served
// without the key, so the channel key is never sent with it.
export function buildContentRequest(ctx) {
  if (ctx.artifactKey !== "video") throw new Error("artifact_not_found");
  const url = trimmed(ctx.state && ctx.state.video_url);
  if (!url) throw new Error("artifact_not_found");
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
