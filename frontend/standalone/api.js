import { UiMessage, UiMessageBox } from "../src/ui";
let csrf = "";
let confirmMutation;
export function registerConfirmation(handler) {
  confirmMutation = handler;
  return () => {
    if (confirmMutation === handler) confirmMutation = undefined;
  };
}
// Share concurrent polling reads, never cache completed responses or writes.
const reads = new Map();
export function api(path, method = "GET", data) {
  if (method !== "GET") {
    reads.clear();
    return request(path, method, data);
  }
  if (reads.has(path)) return reads.get(path);
  const pending = request(path, method, data).finally(() => {
    if (reads.get(path) === pending) reads.delete(path);
  });
  reads.set(path, pending);
  return pending;
}
async function request(path, method, data, verified = false) {
  const options = {
    method,
    redirect: "error",
    headers: { "X-CSRF-Token": csrf },
  };
  if (data instanceof FormData) options.body = data;
  else if (method !== "GET") {
    options.headers["Content-Type"] = "application/json";
    options.body = JSON.stringify(data ?? {});
  }
  const result = await fetch("./api/" + path, options);
  if (!result.ok) {
    const error = await result.json().catch(() => ({}));
    if (
      result.status === 428 &&
      error.action &&
      !verified &&
      method !== "GET" &&
      confirmMutation
    ) {
      const original = options.headers["X-CSRF-Token"];
      const payload = JSON.parse(options.body);
      return confirmMutation(error.action, error.mfa, (auth) => {
        if (csrf !== original) throw Error("登录状态已变化，请重新操作");
        return request(path, method, { ...payload, ...auth }, true);
      });
    }
    if (result.status === 401 && path !== "login")
      window.dispatchEvent(new Event("owner-logout"));
    throw Object.assign(Error(error.error || "操作未完成，请刷新后重试"), {
      status: result.status,
    });
  }
  if (path === "backup") return result.blob();
  const obj = await result.json();
  if (obj.csrf !== undefined) csrf = obj.csrf;
  return obj;
}
export async function confirmAction(message, title, label = "确认") {
  await UiMessageBox.confirm(message, title, {
    confirmButtonText: label,
    cancelButtonText: "取消",
    type: "warning",
  });
}
export function notify(e) {
  if (e !== "cancel" && e !== "close") UiMessage.error(e.message || String(e));
}
const accessID = ["access_key_id", "Access Key ID"];
const accessSecret = ["secret_access_key", "Secret Access Key", true];
export const dnsProviders = {
  cloudflare: {
    name: "Cloudflare",
    fields: [["token", "API Token", true]],
    url: "https://dash.cloudflare.com/profile/api-tokens",
    hint: "为要管理的域名授权区域读取和 DNS 编辑权限。",
  },
  aliyun: {
    name: "阿里云 DNS",
    fields: [accessID, ["access_key_secret", "AccessKey Secret", true]],
    hint: "在 RAM 控制台创建 AccessKey，授权读取域名和管理解析记录。",
  },
  tencent: {
    name: "腾讯云 DNSPod",
    fields: [
      ["secret_id", "SecretId"],
      ["secret_key", "SecretKey", true],
    ],
    hint: "使用腾讯云访问管理中的 API 密钥。若持有传统 Token，请选择 DNSPod（传统 Token）。",
  },
  dnspod: {
    name: "DNSPod（传统 Token）",
    fields: [
      ["token_id", "Token ID"],
      ["token", "Token", true],
    ],
    url: "https://console.dnspod.cn/account/token",
    hint: "填写同一条传统 Token 的 ID 和密钥。",
  },
  powerdns: {
    name: "PowerDNS（自建）",
    fields: [
      [
        "endpoint",
        "API 地址",
        false,
        "例如 https://dns.example.com 或 http://10.0.0.2:8081",
      ],
      ["server_id", "服务器 ID", false, "默认 localhost"],
      ["api_key", "API Key", true],
    ],
    hint: "使用 PowerDNS 权威服务器的 API 地址，可带 /api/v1。服务器 ID 通常留空。请使用 HTTPS，明文 HTTP 仅用于可信内网。",
  },
  route53: {
    name: "AWS Route 53",
    fields: [accessID, accessSecret],
    hint: "使用 IAM 访问密钥，授权列出托管区域、读取及修改记录。仅显示公有托管区域。",
  },
  godaddy: {
    name: "GoDaddy",
    fields: [["pat", "个人访问令牌（PAT）", true]],
    hint: "请使用有域名读取和 DNS 写入权限的 GoDaddy v3 个人访问令牌。",
  },
  volcengine: {
    name: "火山引擎 DNS",
    fields: [accessID, accessSecret],
    hint: "使用火山引擎访问控制中的密钥，授权管理云解析 DNS。",
  },
};
export const providerName = (key) => dnsProviders[key]?.name || key;
export const lines = (text) =>
  text
    .split(/\r?\n/)
    .map((s) => s.trim())
    .filter(Boolean);
export const address = (settings) =>
  [settings.ipv4, settings.ipv6].filter(Boolean).join(" / ");
export const pendingSites = (model) =>
  model.sites.filter(
    (s) => s.enabled && s.account_id && s.dns_status !== "ready",
  );
export const dateLabel = (v) =>
  v ? new Date(v).toLocaleString("zh-CN", { hour12: false }) : "—";
export const certDays = (v) =>
  v ? Math.ceil((Date.parse(v.expires) - Date.now()) / 86400000) : null;
export const statusLabel = (s) =>
  !s.enabled
    ? "已停用"
    : s.dns_status === "error"
      ? "解析失败"
      : s.dns_status !== "ready"
        ? "待同步"
        : s.targets?.length
          ? "有效目标"
          : "空白页面";
