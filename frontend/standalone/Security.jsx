import React, { useEffect, useState, useRef } from "react";
import {
  UiAlert,
  UiButton,
  UiCard,
  UiDialog,
  UiInput,
  UiTable,
  UiTableColumn,
  UiTag,
} from "../src/ui";
import PageControls from "../src/components/PageControls";
import { Search } from "../src/kube-design/icons";
import { api, confirmAction, dateLabel, notify } from "./api";
import { Field, Popup, useTask } from "./Forms";
import "./security.css";

export function useSecurityData(path = "security", interval = 10000) {
  const [data, setData] = useState(null),
    [error, setError] = useState("");
  const seq = useRef(0),
    auditCursor = useRef("");
  const load = async () => {
    const id = ++seq.current;
    try {
      const next = await api(
        path + (path === "security/audit" ? auditCursor.current : ""),
      );
      if (id === seq.current) {
        if (path === "security/audit") {
          if (next.reset || next.events.length)
            auditCursor.current =
              "?stream=" +
              encodeURIComponent(next.stream) +
              "&after=" +
              (next.events[0]?.id || 0);
          setData((old) => ({
            ...next,
            events: next.reset
              ? next.events
              : [...next.events, ...(old?.events || [])].slice(0, next.limit),
          }));
        } else setData(next);
        setError("");
      }
    } catch (e) {
      if (id === seq.current) setError(e.message);
    }
  };
  useEffect(() => {
    load();
    const refresh = () => {
      if (!document.hidden) load();
    };
    const timer = setInterval(refresh, interval);
    document.addEventListener("visibilitychange", refresh);
    window.addEventListener("security-refresh", refresh);
    return () => {
      seq.current++;
      clearInterval(timer);
      document.removeEventListener("visibilitychange", refresh);
      window.removeEventListener("security-refresh", refresh);
    };
  }, [path, interval]);
  return { data, error, load };
}
export function OTPField({ value, change, id = "otp" }) {
  return (
    <Field
      label="动态验证码或一次性恢复码"
      id={id}
      value={value}
      change={change}
      autoComplete="one-time-code"
      placeholder="请输入未使用过的验证码或恢复码"
    />
  );
}
export function AuthFields({ mfa, value, change }) {
  return (
    <div className="ao-grid">
      <Field
        label="当前管理员密码"
        id="auth-current"
        secret
        value={value.current_password || ""}
        change={(v) => change({ ...value, current_password: v })}
        autoComplete="current-password"
      />
      {mfa && (
        <OTPField
          value={value.otp || ""}
          change={(otp) => change({ ...value, otp })}
        />
      )}
    </div>
  );
}
function FactorDialog({ action, close, done }) {
  const [auth, setAuth] = useState({}),
    [binding, setBinding] = useState(null),
    [code, setCode] = useState(""),
    [busy, run] = useTask();
  const enrolling = action === "enroll";
  const title = enrolling
    ? "开启二步验证"
    : action === "disable"
      ? "关闭二步验证"
      : "重新生成恢复码";
  const submit = () =>
    run(async () => {
      if (binding) {
        const data = await api("security/enable", "POST", {
          code: code.trim(),
        });
        done(data.codes);
      } else {
        const data = await api("security/" + action, "POST", auth);
        setAuth({});
        if (enrolling) setBinding(data);
        else done(data.codes);
      }
    });
  return (
    <Popup
      title={title}
      busy={busy}
      close={close}
      submit={submit}
      label={binding ? "验证并开启" : enrolling ? "下一步" : "确认" + title}
    >
      {binding ? (
        <>
          <p>
            在 Google Authenticator 等验证器中添加账号，扫描二维码后输入 6
            位动态验证码。二维码 10 分钟内有效，请勿分享。
          </p>
          <img className="factor-qr" alt="验证器绑定二维码" src={binding.qr} />
          <details>
            <summary>无法扫码？查看手动输入密钥</summary>
            <code className="factor-key">{binding.secret}</code>
          </details>
          <Field
            id="bind-code"
            label="6 位动态验证码"
            value={code}
            change={setCode}
            autoComplete="one-time-code"
          />
        </>
      ) : (
        <>
          <p>
            {enrolling
              ? "先验证管理员密码，下一步使用手机验证器扫码。"
              : action === "disable"
                ? "关闭后仅凭密码就能登录，所有恢复码随即作废。"
                : "旧恢复码将全部作废，请保管好下一步显示的新恢复码。"}
          </p>
          <AuthFields mfa={!enrolling} value={auth} change={setAuth} />
        </>
      )}
    </Popup>
  );
}
function RecoveryDialog({ codes, close }) {
  const download = () => {
    const link = document.createElement("a");
    link.download = "leap-recovery-codes.txt";
    link.href = URL.createObjectURL(
      new Blob([codes.join("\n") + "\n"], { type: "text/plain" }),
    );
    link.click();
    setTimeout(() => URL.revokeObjectURL(link.href), 2000);
  };
  return (
    <UiDialog
      modelValue
      title="请保存一次性恢复码"
      className="ao-dialog"
      width={520}
      closeOnClickModal={false}
      closeOnPressEscape={false}
      beforeClose={() => {}}
      footer={
        <>
          <UiButton onClick={download}>下载恢复码</UiButton>
          <UiButton type="primary" onClick={close}>
            我已妥善保存
          </UiButton>
        </>
      }
    >
      <p>
        恢复码只显示这一次。手机丢失时，先输入登录密码，再用一个恢复码代替动态验证码。每个只能使用一次，请与登录密码分开保存。
      </p>
      <div className="recovery-codes">
        {codes.map((code) => (
          <code key={code}>{code}</code>
        ))}
      </div>
    </UiDialog>
  );
}
export function Security({ reload, go }) {
  const { data, error, load } = useSecurityData();
  const [action, setAction] = useState(""),
    [codes, setCodes] = useState(null),
    [busy, run] = useTask();
  const revoke = (id) =>
    run(async () => {
      await confirmAction(
        "会话将立即失效，再次访问时需要重新登录。",
        id === "all"
          ? "退出全部设备，包括当前设备？"
          : id === "others"
            ? "下线所有其他设备？"
            : "下线这台设备？",
        "强制下线",
      );
      await api("security/revoke", "POST", { id });
      if (id === "all") {
        window.dispatchEvent(new Event("owner-logout"));
        return;
      }
      await load();
    });
  const done = (c) => {
    setAction("");
    setCodes(c);
    load();
    reload().catch(notify);
  };
  if (!data)
    return <UiAlert title={error || "正在读取安全设置…"} closable={false} />;
  return (
    <>
      {error && <UiAlert title={error} type="warning" closable={false} />}
      <UiCard header="二步验证">
        <div className="security-row">
          <div>
            <strong>手机验证器</strong>{" "}
            <UiTag type={data.enabled ? "success" : "info"}>
              {data.enabled ? "已开启" : "未开启"}
            </UiTag>
            <p className="ao-muted">
              {data.enabled
                ? "每次登录需要密码和动态验证码。剩余 " +
                  data.remaining +
                  " 个一次性恢复码。"
                : "支持 Google Authenticator 和其他 TOTP 验证器。启用后会让其他设备下线。"}
            </p>
          </div>
          <div className="ao-actions">
            {data.enabled ? (
              <>
                <UiButton onClick={() => setAction("regenerate")}>
                  重新生成恢复码
                </UiButton>
                <UiButton onClick={() => setAction("disable")}>
                  关闭二步验证
                </UiButton>
              </>
            ) : (
              <UiButton
                type="primary"
                id="start-mfa"
                onClick={() => setAction("enroll")}
              >
                开启二步验证
              </UiButton>
            )}
          </div>
        </div>
        {data.enabled && data.remaining < 2 && (
          <UiAlert
            title="恢复码即将用尽，请立即重新生成并妥善保存。"
            type="warning"
            closable={false}
          />
        )}
      </UiCard>
      <UiTable
        rowKey="id"
        className="security-table"
        data={data.devices}
        filter={<strong>登录设备 · {data.devices.length}</strong>}
        toolbarActions={
          <>
            <UiButton onClick={load}>刷新</UiButton>
            <UiButton
              disabled={busy || data.devices.length < 2}
              onClick={() => revoke("others")}
            >
              下线其他设备
            </UiButton>
            <UiButton disabled={busy} onClick={() => revoke("all")}>
              退出全部设备
            </UiButton>
          </>
        }
      >
        <UiTableColumn
          label="浏览器与系统"
          children={({ row }) => (
            <>
              {row.name} {row.current && <UiTag type="success">当前设备</UiTag>}
            </>
          )}
        />
        <UiTableColumn label="登录 IP" prop="ip" />
        <UiTableColumn
          label="登录时间"
          children={({ row }) => dateLabel(row.login)}
        />
        <UiTableColumn
          label="最近访问"
          children={({ row }) => dateLabel(row.last_seen)}
        />
        <UiTableColumn
          label="到期时间"
          children={({ row }) => dateLabel(row.until)}
        />
        <UiTableColumn
          label="操作"
          children={({ row }) =>
            row.current ? (
              "—"
            ) : (
              <UiButton disabled={busy} onClick={() => revoke(row.id)}>
                强制下线
              </UiButton>
            )
          }
        />
      </UiTable>
      <UiCard header="登录安全提醒">
        <div className="security-row">
          <p>
            新设备登录、登录 IP 变化、连续 3
            次登录失败、使用恢复码或关闭二步验证时，都会记录安全提醒。
          </p>
          <div className="ao-actions">
            <UiButton onClick={() => go("audit")}>查看审计日志</UiButton>
            <UiButton onClick={() => go("delivery")}>设置 Telegram</UiButton>
          </div>
        </div>
      </UiCard>
      {action && (
        <FactorDialog action={action} done={done} close={() => setAction("")} />
      )}
      {codes && <RecoveryDialog codes={codes} close={() => setCodes(null)} />}
    </>
  );
}

export function Audit() {
  const { data, error } = useSecurityData("security/audit", 20000);
  const [query, setQuery] = useState(""),
    [alerts, setAlerts] = useState(false),
    [page, setPage] = useState(1),
    [size, setSize] = useState(20);
  const [busy, run] = useTask();
  const filtered = (data?.events || []).filter(
    (e) =>
      (!alerts || e.alert) &&
      [e.action, e.actor, e.device, e.ip, e.object, e.result]
        .join(" ")
        .toLowerCase()
        .includes(query.toLowerCase().trim()),
  );
  const current = Math.min(
    page,
    Math.max(1, Math.ceil(filtered.length / size)),
  );
  const read = () =>
    run(async () => {
      await api("security/read", "POST", { id: data.last_alert });
      window.dispatchEvent(new Event("security-refresh"));
    });
  return (
    <>
      {error && <UiAlert title={error} type="warning" closable={false} />}
      <UiTable
        rowKey="id"
        className="security-table"
        data={filtered.slice((current - 1) * size, current * size)}
        emptyText="暂无匹配的操作记录"
        filter={
          <UiInput
            modelValue={query}
            prefixIcon={Search}
            clearable
            onUpdateModelValue={(v) => {
              setQuery(v);
              setPage(1);
            }}
            placeholder="搜索操作、对象、设备或 IP…"
          />
        }
        toolbarActions={
          <>
            <UiButton
              onClick={() => {
                setAlerts(!alerts);
                setPage(1);
              }}
            >
              {alerts ? "全部操作" : "仅看安全提醒"}
            </UiButton>
            <UiButton disabled={!data?.unread || busy} onClick={read}>
              全部已读（{data?.unread || 0}）
            </UiButton>
          </>
        }
        footer={
          <PageControls
            layout="sizes,total,prev,pager,next"
            currentPage={current}
            onUpdateCurrentPage={setPage}
            pageSize={size}
            onUpdatePageSize={setSize}
            total={filtered.length}
          />
        }
      >
        <UiTableColumn label="时间" children={({ row }) => dateLabel(row.at)} />
        <UiTableColumn label="操作者" prop="actor" />
        <UiTableColumn label="操作" prop="action" />
        <UiTableColumn
          label="对象"
          children={({ row }) => (
            <span className="audit-object">{row.object || "—"}</span>
          )}
        />
        <UiTableColumn label="来源 IP" prop="ip" />
        <UiTableColumn label="设备" prop="device" />
        <UiTableColumn
          label="结果"
          children={({ row }) => (
            <UiTag
              type={
                row.alert
                  ? "warning"
                  : row.result.includes("失败")
                    ? "danger"
                    : "success"
              }
            >
              {row.result}
            </UiTag>
          )}
        />
      </UiTable>
    </>
  );
}
