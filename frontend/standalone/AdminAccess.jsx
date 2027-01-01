import AllowList from "./AllowList";
import React, { useState, useEffect } from "react";
import { UiButton, UiCard, UiMessage, UiSwitch, UiAlert } from "../src/ui";
import { Field, Pick, Popup, useTask } from "./Forms";
import { AuthFields, useSecurityData } from "./Security";
import { address, api, providerName, dateLabel, notify } from "./api";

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
      previous_ips: cfg.allowed_ips,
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
              {!locked && !cfg.local_only && (
                <UiButton onClick={() => setAction("remove")}>
                  停用域名
                </UiButton>
              )}
            </div>
          </div>
          <p className="ao-muted" role="status">
            {check ||
              "首次申请证书需要一些时间。确认可以登录后，可在下方关闭公网管理端口。"}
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
              disabled={pending || cfg.local_only}
              placeholder={pending ? "正在读取域名…" : "请选择主域名"}
              options={zones.map((z) => [z.id, z.name])}
            />
            <Field
              label="子域名前缀"
              id="admin-prefix"
              disabled={cfg.local_only}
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
          <div className="setting-line">
            <strong>限制后台域名的访问 IP</strong>
            <UiSwitch
              aria-label="限制后台访问 IP"
              disabled={cfg.stealth}
              modelValue={!allowAll}
              onUpdateModelValue={(v) => setAll(!v)}
            />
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

function Protection({ model, reload }) {
  const {
    config: cfg,
    url,
    client_ip,
    port,
    https_login,
    fixed_local,
    denied,
    managed_by_cli,
  } = model.admin_https;
  const { data: heartbeat } = useSecurityData("security/heartbeat", 10000);
  const [managing, setManaging] = useState(false);
  const [stealth, setStealth] = useState(cfg.stealth);
  const [local, setLocal] = useState(cfg.local_only);
  const [ips, setIPs] = useState(
    cfg.allowed_ips?.replaceAll(" ", ", ") || client_ip,
  );
  useEffect(
    () => setIPs(cfg.allowed_ips?.replaceAll(" ", ", ") || client_ip),
    [cfg.allowed_ips, client_ip],
  );
  const [confirm, setConfirm] = useState(false);
  const changed =
    stealth !== cfg.stealth ||
    local !== cfg.local_only ||
    (managed_by_cli &&
      stealth &&
      ips !== cfg.allowed_ips.replaceAll(" ", ", "));
  const canHide = !!url && (managed_by_cli || !!cfg.allowed_ips);
  const save = async (auth) => {
    await api("admin-access", "PUT", {
      ...auth,
      domain: cfg.domain,
      previous_ips: cfg.allowed_ips,
      stealth,
      local_only: local,
      allowed_ips: managed_by_cli ? ips : "",
    });
    setConfirm(false);
    await reload();
    UiMessage.success("后台访问保护已更新");
  };
  return (
    <UiCard header="后台访问保护">
      <div className="setting-line">
        <div>
          <strong>后台隐身模式</strong>
          <div className="setting-hint">
            {!url
              ? "请先配置后台 HTTPS。"
              : canHide
                ? "断开非白名单 IP 对后台的请求。"
                : "请先开启并保存后台域名的 IP 限制。"}
          </div>
        </div>
        <UiSwitch
          aria-label="后台隐身模式"
          modelValue={stealth}
          disabled={!canHide}
          onUpdateModelValue={setStealth}
        />
      </div>
      {managed_by_cli && stealth && (
        <Field
          label="允许访问的 IP"
          value={ips}
          change={setIPs}
          help={"请保留当前登录 IP " + client_ip + "，多个 IP 用逗号分隔。"}
        />
      )}
      <div className="setting-line">
        <div>
          <strong>关闭公网管理端口（{port}）</strong>
          <div className="setting-hint">
            {fixed_local ? (
              "启动参数已限制管理端口仅在本机监听。"
            ) : !url ? (
              "请先启用 HTTPS 并通过新地址登录。"
            ) : !https_login ? (
              <>
                请通过{" "}
                <a
                  href={url + location.pathname}
                  className="security-summary-link"
                  target="_blank"
                  rel="noreferrer"
                >
                  HTTPS 后台
                </a>{" "}
                登录后再关闭公网管理端口。
              </>
            ) : (
              "仅本机可连接此端口。更换或停用域名前，请先恢复管理端口。"
            )}
          </div>
        </div>
        <UiSwitch
          aria-label="关闭公网管理端口"
          modelValue={local || fixed_local}
          disabled={fixed_local || !url || !https_login}
          onUpdateModelValue={setLocal}
        />
      </div>
      <div className="security-row access-actions">
        <div className="ao-actions">
          <span className="ao-muted">
            本次启动已拦截 {heartbeat?.denied ?? denied} 次
          </span>
          {cfg.allowed_ips && url && (
            <UiButton id="manage-ips" onClick={() => setManaging(true)}>
              管理白名单
            </UiButton>
          )}
        </div>
        {managing && (
          <AllowList
            close={() => {
              setManaging(false);
              reload().catch(notify);
            }}
            reload={reload}
          />
        )}
        {url && (
          <UiButton
            type="primary"
            id="save-protection"
            disabled={!changed}
            onClick={() => setConfirm(true)}
          >
            保存访问保护
          </UiButton>
        )}
      </div>
      {confirm && (
        <Confirmation
          title="确认后台访问保护"
          close={() => setConfirm(false)}
          mfa={model.mfa}
          onSave={save}
        >
          <p>
            {stealth
              ? "仅白名单 IP 能访问后台，白名单外的请求将直接断开。"
              : "隐身模式关闭，沿用原来的访问规则。"}
          </p>
          {!fixed_local && (
            <p>
              {local
                ? "管理端口将仅在 127.0.0.1 监听。请保存下方登录地址。"
                : "管理端口将按启动参数监听，请在安全组限制访问来源。"}
            </p>
          )}
          <strong className="access-url">{url + location.pathname}</strong>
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
      <DomainForm
        key={JSON.stringify(props.model.admin_https.config)}
        {...props}
      />
      <Protection key={props.model.admin_https.config.domain} {...props} />
      <EntryForm {...props} />
    </>
  );
}
