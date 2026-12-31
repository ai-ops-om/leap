import React, { useState, useEffect, useLayoutEffect, useRef } from "react";
import { render } from "react-dom";
import { LocaleProvider } from "@kubed/design-components";
import "@kubed/design-components/esm/styles/index.css";
import "../src/kube-design/layout.css";
import "../src/kube-design/components.css";
import "./local.css";
import { C } from "../src/kube-design/controls";
import { HumanDuotone, Gear2Duotone, Log } from "../src/kube-design/icons";
import {
  UiButton,
  UiInput,
  UiForm,
  UiFormItem,
  UiCard,
  UiMessage,
  UiAlert,
} from "../src/ui";
import ConfirmHost from "../src/ui/ConfirmHost";
import MessageHost from "../src/ui/MessageHost";
import { api, address, pendingSites, notify } from "./api";
import { Settings, Accounts, Field } from "./Management";
import Gateway from "./Gateway";
import Logs from "./Logs";

const setupKey = "gateway.firstSetup";
function readCode() {
  const value = new URLSearchParams(location.hash.slice(1))
    .get("setup")
    ?.trim();
  if (value) history.replaceState(null, "", location.pathname);
  try {
    if (value) sessionStorage.setItem(setupKey, value);
    return value || sessionStorage.getItem(setupKey) || "";
  } catch {
    return value || "";
  }
}
function clearCode() {
  try {
    sessionStorage.removeItem(setupKey);
  } catch {}
}
function Login({ setup, onLogin }) {
  const [code, setCode] = useState(readCode),
    [pass, setPass] = useState(""),
    [again, setAgain] = useState(""),
    [ipv4, set4] = useState(""),
    [ipv6, set6] = useState(""),
    [finding, setFinding] = useState(false),
    [error, setError] = useState(""),
    [busy, setBusy] = useState(false);
  async function discover() {
    if (!code.trim()) return setError("请先填写初始化码");
    setError("");
    setFinding(true);
    try {
      const ip = await api("setup/discover", "POST", { code: code.trim() });
      if (ip.ipv4) set4(ip.ipv4);
      if (ip.ipv6) set6(ip.ipv6);
    } catch (e) {
      setError(e.message);
    } finally {
      setFinding(false);
    }
  }
  useEffect(() => {
    if (!setup) clearCode();
    const update = () => {
      if (setup && location.hash.startsWith("#setup=")) {
        setCode(readCode());
        setError("");
      }
    };
    window.addEventListener("hashchange", update);
    return () => window.removeEventListener("hashchange", update);
  }, [setup]);
  async function submit(e) {
    e.preventDefault();
    if (busy || finding) return;
    setBusy(true);
    setError("");
    try {
      if (setup && !/^[A-Za-z0-9_-]{32}$/.test(code.trim()))
        throw Error("请填写这台机器启动时显示的 32 位初始化码");
      if (setup && pass !== again) throw Error("两次登录密码不一致");
      if (setup && !ipv4.trim() && !ipv6.trim())
        throw Error("请至少填写一个服务器公网 IP，或点击自动识别 IP");
      await api(
        setup ? "setup" : "login",
        "POST",
        setup
          ? { code: code.trim(), password: pass, ipv4, ipv6 }
          : { password: pass },
      );
      clearCode();
      await onLogin();
    } catch (e) {
      setError(e.message);
    } finally {
      setBusy(false);
    }
  }
  return (
    <main className="auth-screen">
      <UiCard
        className={setup ? "auth-card local-install" : "auth-card"}
        header={
          <div className="auth-brand">
            <img src="/favicon.svg?leap" width={28} height={28} alt="" />
            <strong>leap</strong>
          </div>
        }
      >
        <div className="auth-heading">
          <h1>{setup ? "首次设置" : "登录管理后台"}</h1>
          <p>
            {setup
              ? "确认本机公网 IP 并设置登录密码。以后可在设置中修改。"
              : "输入管理员密码，管理本机站点。"}
          </p>
        </div>
        <UiForm id="auth-form" onSubmit={submit} disabled={busy}>
          {setup && (
            <UiFormItem label="这台机器的初始化码">
              <UiInput
                id="code"
                modelValue={code}
                onUpdateModelValue={setCode}
                autoComplete="off"
                placeholder="程序启动时显示的初始化码"
              />
            </UiFormItem>
          )}
          {setup && (
            <>
              <div className="local-ip-fields">
                <Field
                  id="ipv4"
                  label="公网 IPv4"
                  value={ipv4}
                  change={set4}
                  placeholder="例如 203.0.113.10"
                />
                <Field
                  id="ipv6"
                  label="公网 IPv6"
                  value={ipv6}
                  change={set6}
                  placeholder="例如 2001:db8::1"
                />
              </div>
              <div className="local-ip-help">
                <UiButton
                  nativeType="button"
                  onClick={discover}
                  loading={finding}
                >
                  自动识别 IP
                </UiButton>
                <span>
                  至少填写一个。通过 ipify 识别出口 IP，请与服务器控制台核对。
                </span>
              </div>
            </>
          )}
          <UiFormItem label={setup ? "设置登录密码" : "登录密码"}>
            <UiInput
              id="password"
              type="password"
              showPassword
              autoComplete={setup ? "new-password" : "current-password"}
              placeholder={setup ? "至少 12 个字符" : "请输入登录密码"}
              modelValue={pass}
              onUpdateModelValue={setPass}
            />
          </UiFormItem>
          {setup && (
            <UiFormItem label="确认登录密码">
              <UiInput
                id="confirm"
                type="password"
                showPassword
                autoComplete="new-password"
                modelValue={again}
                onUpdateModelValue={setAgain}
              />
            </UiFormItem>
          )}
          {error && <UiAlert title={error} type="error" closable={false} />}
          <UiButton
            type="primary"
            className="auth-submit"
            nativeType="submit"
            loading={busy}
          >
            {setup ? "完成设置，进入总览" : "登录"}
          </UiButton>
        </UiForm>
      </UiCard>
    </main>
  );
}

const pages = [
  ["sites", "站点管理"],
  ["accounts", "DNS 账号", "link"],
  ["logs", "日志", "log"],
  ["settings", "服务器设置", "gear"],
];
const gatewayTabs = ["sites", "certificates"];
const go = (route) => {
  location.hash = route;
};
function TopBar({ view, logout }) {
  return (
    <div id="kube-top-navigation">
      <C.TopNavigation>
        <div className="console-global-bar">
          <div className="console-global-brand">
            <C.Link href="#overview" ariaLabel="leap 总览">
              <img src="/favicon.svg?leap" width={28} height={28} alt="" />
              <strong>leap</strong>
            </C.Link>
          </div>
          <div className="console-global-tools">
            {pages.map(([id, label, icon]) => (
              <C.Button
                key={id}
                variant="icon"
                className="console-tool-button"
                ariaLabel={label}
                tooltip={label}
                nativeButtonAttributes={{
                  "aria-current":
                    id === view ||
                    (id === "logs" && view === "requests") ||
                    (id === "settings" && view === "backup") ||
                    (id === "sites" && gatewayTabs.includes(view))
                      ? "page"
                      : undefined,
                }}
                onClick={() => go(id)}
              >
                {id === "settings" ? (
                  <Gear2Duotone size={22} />
                ) : id === "sites" ? (
                  <svg
                    width="22"
                    height="22"
                    viewBox="0 0 24 24"
                    aria-hidden="true"
                    fill="none"
                    stroke="currentColor"
                    strokeWidth="1.7"
                  >
                    <circle
                      cx="12"
                      cy="12"
                      r="10"
                      fill="currentColor"
                      fillOpacity=".1"
                    />
                    <ellipse cx="12" cy="12" rx="4.5" ry="10" />
                    <path d="M2.6 8.5h18.8M2.6 15.5h18.8" />
                  </svg>
                ) : id === "logs" ? (
                  <Log size={22} />
                ) : (
                  <C.Icon name={icon} size={22} />
                )}
              </C.Button>
            ))}
            <div className="console-global-account">
              <C.ButtonDropdown
                text="admin"
                ariaLabel="管理员菜单"
                triggerContent={
                  <span className="account-trigger">
                    <span className="account-avatar">
                      <HumanDuotone size={23} />
                    </span>
                    <span className="account-trigger-name">
                      <strong>admin</strong>
                      <small>系统管理员</small>
                    </span>
                    <C.Icon name="chevron-down" />
                  </span>
                }
                items={[
                  { id: "settings", text: "修改密码", iconName: "wrench" },
                  { id: "logout", text: "登出", iconName: "logout" },
                ]}
                onItemClick={({ detail }) =>
                  detail.id === "logout" ? logout() : go("settings")
                }
              />
            </div>
          </div>
        </div>
      </C.TopNavigation>
    </div>
  );
}
function Overview({ model, reload }) {
  const ip = address(model.settings),
    pending = pendingSites(model).length,
    ready = model.sites.filter(
      (s) => s.enabled && s.dns_status === "ready",
    ).length;
  const steps = [
    [
      "settings",
      "确认服务器 IP",
      !!ip,
      ip || "填写或自动识别这台机器的公网 IP",
    ],
    [
      "accounts",
      "添加 DNS 账号",
      model.accounts.length > 0,
      model.accounts.length
        ? `已添加 ${model.accounts.length} 个账号`
        : "连接管理域名解析的服务商",
    ],
    [
      "sites",
      "创建入口站点",
      !!model.sites.length,
      model.sites.length
        ? `已创建 ${model.sites.length} 个站点`
        : "选择主域名或二级域名，填写跳转目标",
    ],
    [
      "sites",
      "同步域名解析",
      ready > 0 && !pending,
      pending
        ? `${pending} 个站点等待同步或处理`
        : ready
          ? `服务商已确认 ${ready} 个站点的记录`
          : "启用站点后，将域名指向这台机器",
    ],
  ];
  return (
    <section className="ao-workspace gateway-page">
      <C.Header
        variant="h1"
        iconName="grid-view"
        description={model.http_only ? "本机 HTTP 预览" : "按需 HTTPS 已启用"}
        actions={<UiButton onClick={reload}>刷新状态</UiButton>}
      >
        总览
      </C.Header>
      <div className="local-stats">
        {[
          ["站点总数", model.sites.length],
          ["已启用", ready],
          ["待同步解析", pending],
        ].map(([label, n]) => (
          <UiCard key={label}>
            <span>{label}</span>
            <strong>{n}</strong>
          </UiCard>
        ))}
      </div>
      <div className="local-heading">
        <h2>新手引导</h2>
        <span>点击任意一项，前往对应页面配置</span>
      </div>
      <UiCard className="local-check">
        <div className="check-title">
          <C.Icon name="network-duotone" size={24} />
          <strong>站点接入</strong>
          <span>
            {steps.filter((s) => s[2]).length} / {steps.length} 已完成
          </span>
        </div>
        <ol className="setup-list">
          {steps.map(([id, title, done, description], i) => (
            <li key={title} className={done ? "complete" : ""}>
              <button data-go={id} onClick={() => go(id)}>
                <span className="step-dot">{done ? "✓" : i + 1}</span>
                <span>
                  <strong>{title}</strong>
                  <small>{description}</small>
                </span>
                <C.Icon name="chevron-right" />
              </button>
            </li>
          ))}
        </ol>
      </UiCard>
    </section>
  );
}
function App() {
  const [status, setStatus] = useState(null),
    [model, setModel] = useState(null),
    [view, setView] = useState(location.hash.slice(1)),
    [error, setError] = useState("");
  const version = useRef(0);
  async function reload() {
    const generation = ++version.current;
    const data = await api("state");
    if (generation === version.current)
      setModel({
        ...data,
        sites: data.sites || [],
        accounts: data.accounts || [],
        groups: data.groups || [],
      });
  }
  async function login() {
    await reload();
    go("overview");
    setView("overview");
    setStatus({ authenticated: true });
  }
  function clear() {
    ++version.current;
    setModel(null);
    setStatus({ authenticated: false });
    go("overview");
    UiMessage.closeAll();
  }
  async function logout() {
    try {
      await api("logout", "POST");
      clear();
    } catch (e) {
      notify(e);
    }
  }
  useEffect(() => {
    const route = () => {
      UiMessage.closeAll();
      setView(location.hash.slice(1));
    };
    document
      .querySelector("#leap-boot a")
      ?.addEventListener("click", (event) => {
        event.preventDefault();
        location.reload();
      });
    window.addEventListener("hashchange", route);
    window.addEventListener("owner-logout", clear);
    api("status")
      .then(async (data) => {
        if (data.authenticated) await reload();
        setStatus(data);
      })
      .catch((e) => setError(e.message));
    return () => {
      window.removeEventListener("hashchange", route);
      window.removeEventListener("owner-logout", clear);
    };
  }, []);
  useEffect(() => {
    if (
      !status?.authenticated ||
      !["overview", "sites", "accounts", ""].includes(view)
    )
      return;
    let running = false;
    const refresh = async () => {
      if (running || document.hidden || document.querySelector("dialog[open]"))
        return;
      running = true;
      try {
        await reload();
      } catch (e) {
        if (e.status !== 401) notify(e);
      } finally {
        running = false;
      }
    };
    const timer = setInterval(refresh, 30000);
    document.addEventListener("visibilitychange", refresh);
    return () => {
      clearInterval(timer);
      document.removeEventListener("visibilitychange", refresh);
    };
  }, [view, status?.authenticated]);
  // Keep the original HTML indicator until the first usable screen is committed.
  useLayoutEffect(() => {
    if (status || error) document.getElementById("leap-boot")?.remove();
  }, [status, error]);
  if (error)
    return (
      <main className="auth-screen">
        <UiCard className="auth-card" header="无法连接管理后台">
          <div className="auth-actions" role="alert">
            <span>请检查网络连接或服务状态后重试。</span>
            <UiButton type="primary" onClick={() => location.reload()}>
              重新加载
            </UiButton>
          </div>
        </UiCard>
      </main>
    );
  if (!status) return null;
  if (!status.authenticated || !model)
    return <Login setup={status.setup_required} onLogin={login} />;
  const props = { model, reload, view, go };
  return (
    <div className="console-root">
      <TopBar view={view} logout={logout} />
      <div className="console-workspace">
        <div className="console-region console-region-gateway console-navigation-collapsed">
          <div className="console-region-body">
            <div className="console-page-scroll">
              <main className="app-main" id="main-content">
                {gatewayTabs.includes(view) ? (
                  <Gateway {...props} />
                ) : view === "accounts" ? (
                  <Accounts {...props} />
                ) : ["logs", "requests"].includes(view) ? (
                  <Logs view={view} />
                ) : ["settings", "backup"].includes(view) ? (
                  <Settings {...props} />
                ) : (
                  <Overview {...props} />
                )}
              </main>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}
render(
  <LocaleProvider
    currentLocale="zh"
    locales={{ zh: { KUBE_NO_AVAILABLE_DATA: "暂无可选项" } }}
    ignoreWarnings
  >
    <>
      <App />
      <ConfirmHost />
      <MessageHost />
    </>
  </LocaleProvider>,
  document.getElementById("app"),
);
