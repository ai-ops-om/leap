import React, { useState, useEffect } from "react";
import { UiButton, UiCard, UiMessage, UiSwitch, UiAlert } from "../src/ui";
import { Field, Pick, Popup, useTask } from "./Management";
import { AuthFields } from "./Security";
import { address, api, providerName, dateLabel } from "./api";

const currentPath = () => location.pathname.replace(/\/$/, "");
function Confirmation({ title, mfa, onSave, close, children }) {
  const [auth, setAuth] = useState({}),
    [busy, run] = useTask();
  return (
    <Popup
      title={title}
      busy={busy}
      close={close}
      label="确认保存"
      submit={() =>
        run(async () => {
          if (!auth.current_password || (mfa && !auth.otp))
            throw Error("请完成身份验证");
          await onSave(auth);
        })
      }
    >
      {children}
      <AuthFields mfa={mfa} value={auth} change={setAuth} />
    </Popup>
  );
}

function DomainForm({ model, reload }) {
  const {
    config: cfg,
    client_ip: ip,
    url,
    managed_by_cli: locked,
  } = model.admin_https;
  const [account, setAccount] = useState(
      model.accounts.find((a) => a.id === cfg.account_id)?.id ||
        model.accounts[0]?.id ||
        "",
    ),
    [zones, setZones] = useState([]),
    [zoneID, setZoneID] = useState(""),
    [prefix, setPrefix] = useState(cfg.domain?.split(".")[0] || "admin"),
    [allowAll, setAll] = useState(!!cfg.domain && !cfg.allowed_ips),
    [ips, setIPs] = useState(cfg.allowed_ips?.replaceAll(" ", ", ") || ip),
    [error, setError] = useState(""),
    [pending, setPending] = useState(false),
    [action, setAction] = useState(""),
    [retry, setRetry] = useState(0),
    [check, setCheck] = useState(""),
    [checking, runCheck] = useTask();
  const zone = zones.find((z) => z.id === zoneID);
  const label = prefix.trim().toLowerCase();
  const valid = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(label);
  const domain =
    zone && valid
      ? label + "." + zone.name.toLowerCase().replace(/\.$/, "")
      : "";
  const target = domain
    ? "https://" +
      domain +
      (model.https_port === 443 ? "" : ":" + model.https_port) +
      location.pathname
    : "";
  useEffect(() => {
    if (!account || locked || model.http_only) return;
    let stale = false;
    setPending(true);
    setError("");
    setZones([]);
    setZoneID("");
    api("accounts/" + encodeURIComponent(account) + "/zones")
      .then((data) => {
        if (stale) return;
        if (!data.length) throw Error("该账号暂无托管域名，请检查服务商授权。");
        setZones(data);
        const selected = data.find(
          (z) => account === cfg.account_id && z.id === cfg.zone_id,
        );
        setZoneID(selected?.id || (data.length === 1 ? data[0].id : ""));
      })
      .catch((e) => {
        if (!stale) setError(e.message);
      })
      .finally(() => {
        if (!stale) setPending(false);
      });
    return () => {
      stale = true;
    };
  }, [account, retry, locked, model.http_only]);
  const verify = () =>
    runCheck(async () => {
      setCheck("");
      try {
        const data = await api("admin-https/check");
        setCheck(
          "本机解析和证书验证通过，证书有效期至 " +
            dateLabel(data.expires) +
            "。请打开上方地址确认可以登录。",
        );
      } catch (e) {
        setCheck(e.message);
      }
    });
  const save = async (auth) => {
    const remove = action === "remove";
    await api("admin-https", remove ? "DELETE" : "PUT", {
      ...auth,
      previous: cfg.domain,
      ...(remove
        ? {}
        : {
            account_id: account,
            zone_id: zoneID,
            prefix: label,
            domain,
            allowed_ips: ips,
            public: allowAll,
          }),
    });
    setAction("");
    setCheck("");
    if (url && location.origin === url && (remove || domain !== cfg.domain)) {
      setCheck("原后台域名已停用，请使用服务器 IP 加端口或新域名重新登录。");
      return;
    }
    await reload();
    UiMessage.success(
      remove
        ? "后台域名已停用，解析记录已保留"
        : "已绑定后台域名，请检查 HTTPS",
    );
  };
  return (
    <UiCard header="后台 HTTPS">
      {url && (
        <div className="access-current">
          <div className="security-row access-row">
            <a
              className="security-summary-link"
              href={url + location.pathname}
              target="_blank"
              rel="noreferrer"
            >
              {url + location.pathname}
            </a>
            <div className="ao-actions access-actions">
              <UiButton onClick={verify} loading={checking}>
                检查 HTTPS
              </UiButton>
              {!locked && (
                <UiButton onClick={() => setAction("remove")}>
                  停用域名
                </UiButton>
              )}
            </div>
          </div>
          <p className="ao-muted" role="status">
            {check ||
              "首次申请证书需要一些时间。确认新地址可以登录后，建议在安全组关闭公网管理端口。"}
          </p>
        </div>
      )}
      {model.http_only || locked ? (
        <p>
          {locked
            ? "后台域名由启动参数 --admin-domain 管理。"
            : "当前服务以 HTTP 预览模式启动，无法申请证书。"}
        </p>
      ) : !model.accounts.length ? (
        <p>
          请先
          <a className="security-summary-link" href="#accounts">
            添加 DNS 账号
          </a>
          ，再选择托管域名。
        </p>
      ) : (
        <>
          <div className="ao-grid access-domains">
            <Pick
              label="DNS 账号"
              value={account}
              change={(v) => {
                setAccount(v);
                setZoneID("");
              }}
              options={model.accounts.map((a) => [
                a.id,
                a.name + " · " + providerName(a.provider),
              ])}
            />
            <Pick
              label="托管主域名"
              filterable
              value={zoneID}
              change={setZoneID}
              disabled={pending}
              placeholder={pending ? "正在读取域名…" : "请选择主域名"}
              options={zones.map((z) => [z.id, z.name])}
            />
            <Field
              label="子域名前缀"
              id="admin-prefix"
              value={prefix}
              change={setPrefix}
              placeholder="例如 admin"
            />
          </div>
          {error && (
            <div className="security-row access-row">
              <span>{error}</span>
              <UiButton onClick={() => setRetry(retry + 1)}>重新读取</UiButton>
            </div>
          )}
          <div className="access-preview">
            <strong>
              {target || (!valid ? "请填写一段子域名前缀" : "请选择托管主域名")}
            </strong>
            <p>
              将解析到 {address(model.settings)}
              。仅添加缺少的记录，遇到冲突时停止。
            </p>
          </div>
          <div className="delivery-switch">
            <UiSwitch
              aria-label="限制后台访问 IP"
              modelValue={!allowAll}
              onUpdateModelValue={(v) => setAll(!v)}
            />
            <strong>限制后台域名的访问 IP</strong>
          </div>
          {allowAll ? (
            <UiAlert
              type="warning"
              closable={false}
              title="任何能访问 443 端口的人都可连接此后台域名。原管理端口的安全组规则不适用于 443。"
            />
          ) : (
            <Field
              label="允许访问的 IP"
              id="admin-ips"
              value={ips}
              change={setIPs}
              help={
                "当前登录 IP 为 " + ip + "，请保留该地址。多个 IP 用逗号分隔。"
              }
            />
          )}
          <div className="ao-actions access-actions">
            <UiButton
              id="admin-domain-save"
              type="primary"
              disabled={!domain || pending || (!allowAll && !ips.trim())}
              onClick={() => setAction("save")}
            >
              {url ? "更新后台域名" : "启用 HTTPS"}
            </UiButton>
          </div>
        </>
      )}
      {action && (
        <Confirmation
          mfa={model.mfa}
          close={() => setAction("")}
          title={action === "remove" ? "停用后台域名" : "确认后台地址"}
          onSave={save}
        >
          {action === "remove" ? (
            <p>
              停用 {cfg.domain} 后保留 DNS 记录。请确认可以通过 IP 加端口登录。
            </p>
          ) : (
            <>
              <strong className="access-url">{target}</strong>
              <p>
                将同步解析到 {address(model.settings)} 并启用 HTTPS。
                {allowAll
                  ? "后台域名不限制来源 IP。"
                  : "仅允许指定 IP 访问后台域名。"}
                {url && domain !== cfg.domain
                  ? "原域名将立即停用，旧解析保留。"
                  : ""}
              </p>
            </>
          )}
        </Confirmation>
      )}
    </UiCard>
  );
}

function EntryForm({ model }) {
  const current = currentPath();
  const [path, setPath] = useState(current),
    [mode, setMode] = useState("");
  const valid = /^\/[a-zA-Z0-9_-]{6,64}$/.test(path) && path !== "/bundle";
  const base = model.admin_https.url || location.origin;
  const generate = () =>
    setPath(
      "/" +
        Array.from(crypto.getRandomValues(new Uint8Array(12)), (n) =>
          n.toString(16).padStart(2, "0"),
        ).join(""),
    );
  const save = async (auth) => {
    const result = await api(
      "admin-entry",
      mode === "remove" ? "DELETE" : "PUT",
      { ...auth, path },
    );
    location.replace(result.path + "#access");
  };
  return (
    <UiCard header="安全入口">
      <div className="security-row access-row">
        <strong>{current ? "已开启" : "未开启"}</strong>
        <UiButton onClick={generate}>随机生成</UiButton>
      </div>
      <Field
        id="admin-path"
        label="登录路径"
        value={path}
        change={setPath}
        placeholder="/my-admin-83"
        help="以 / 开头，后面填写 6 至 64 位字母、数字、短横线或下划线。"
      />
      {valid && (
        <div className="access-preview">
          <strong>{base + path + "/"}</strong>
        </div>
      )}
      <p className="ao-muted">
        对 IP
        端口和后台域名同时生效。访问根地址或错误入口时，浏览器会跳转到访问者自己的
        127.0.0.1，正确入口仍需登录。
      </p>
      <div className="ao-actions access-actions">
        <UiButton
          type="primary"
          id="entry-save"
          disabled={!valid || path === current}
          onClick={() => setMode("save")}
        >
          {current ? "更新安全入口" : "开启安全入口"}
        </UiButton>
        {current && (
          <UiButton onClick={() => setMode("remove")}>关闭安全入口</UiButton>
        )}
      </div>
      {mode && (
        <Confirmation
          title={mode === "remove" ? "关闭安全入口" : "请先保存新登录地址"}
          close={() => setMode("")}
          mfa={model.mfa}
          onSave={save}
        >
          <strong className="access-url">
            {location.origin + (mode === "remove" ? "" : path) + "/"}
          </strong>
          <p>保存后当前页面会自动切换，其他设备将下线。请更新收藏夹。</p>
        </Confirmation>
      )}
    </UiCard>
  );
}

export default function AdminAccess(props) {
  return (
    <>
      {!window.isSecureContext && (
        <UiAlert
          type="warning"
          closable={false}
          title="当前使用 HTTP，请在可信网络操作，确保管理端口仅允许你的 IP 访问。"
        />
      )}
      <DomainForm {...props} />
      <EntryForm {...props} />
    </>
  );
}
