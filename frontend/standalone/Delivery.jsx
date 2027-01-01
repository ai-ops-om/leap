import React, { useState } from "react";
import { UiButton, UiCard, UiSwitch, UiAlert, UiMessage } from "../src/ui";
import { api, dateLabel } from "./api";
import { Field, Pick, Popup, useTask } from "./Forms";
import { HealthSummary } from "./SiteTools";
import { AuthFields, useSecurityData } from "./Security";

export default function Delivery() {
  const { data, error, load } = useSecurityData("security", 5000);
  if (!data)
    return <UiAlert title={error || "正在读取发送设置…"} closable={false} />;
  return (
    <DeliveryForm
      data={data.delivery}
      error={error}
      load={load}
      mfa={data.enabled}
    />
  );
}
function DeliveryForm({ data, error, load, mfa }) {
  const [o, setOptions] = useState(data.options),
    [token, setToken] = useState(""),
    [smtp, setSMTP] = useState(""),
    [password, setPassword] = useState(""),
    [again, setAgain] = useState(""),
    [auth, setAuth] = useState({}),
    [action, setAction] = useState(""),
    [busy, run] = useTask();
  const set = (k, v) => setOptions((prev) => ({ ...prev, [k]: v }));
  const field = (key, label, placeholder) => (
    <Field
      key={key}
      id={"dest-" + key}
      label={label}
      value={o[key] || ""}
      change={(v) => set(key, v)}
      placeholder={placeholder}
    />
  );
  const monitor = o.monitor || {};
  const telegram = o.alerts || o.telegram || monitor.notify;
  const hasChecks =
    monitor.dns || monitor.certificate || monitor.expiry || monitor.targets;
  const toggle = (key, label, hint) => {
    const base = ["alerts", "email", "telegram"].includes(key);
    const checked = base
      ? o[key]
      : key === "no_recovery"
        ? !monitor[key]
        : !!monitor[key];
    return (
      <div className="setting-line" key={key}>
        <div>
          <strong>{label}</strong>
          {hint && <div className="setting-hint">{hint}</div>}
        </div>
        <div className={base ? "delivery-switch" : ""}>
          <UiSwitch
            aria-label={label}
            modelValue={checked}
            onUpdateModelValue={(v) =>
              base
                ? set(key, v)
                : set("monitor", {
                    ...monitor,
                    [key]: key === "no_recovery" ? !v : v,
                  })
            }
          />
        </div>
      </div>
    );
  };
  const enabled = o.telegram || o.email;
  const dirty = !!(
    token ||
    smtp ||
    password ||
    again ||
    JSON.stringify(o) !== JSON.stringify(data.options)
  );
  const submit = () =>
    run(async () => {
      if (action === "save") {
        if (enabled && password !== again) throw Error("两次备份密码不一致");
        const result = await api("security/delivery", "POST", {
          ...auth,
          options: o,
          bot_token: token,
          smtp_password: smtp,
          backup_password: password,
        });
        setOptions(result.options);
        setToken("");
        setSMTP("");
        setPassword("");
        setAgain("");
        UiMessage.success("通知与备份设置已保存");
      } else {
        await api("security/send", "POST", auth);
        UiMessage.success("已提交加密备份，请查看下方发送记录");
      }
      setAction("");
      setAuth({});
      await load();
    });
  const test = (channel) =>
    run(async () => {
      await api("security/test", "POST", { channel });
      UiMessage.success("已提交测试消息");
      await load();
    });
  const placeholder = (saved) => (saved ? "已保存，留空保留原值" : "请输入");
  return (
    <>
      {error && <UiAlert title={error} type="warning" closable={false} />}
      <div className="settings-pairs">
        <UiCard header="站点监控">
          {toggle("dns", "DNS 解析", "每 5 分钟核对解析与服务器 IP")}
          {toggle(
            "certificate",
            "证书签发与到期",
            "签发或续签失败，或剩余 7、3、1 天时提醒",
          )}
          {toggle(
            "targets",
            "跳转目标",
            "仅检查公网目标，所有地址不可用时提醒",
          )}
          {toggle("expiry", "域名到期", "注册到期前 30、15、7、3、1 天提醒")}
        </UiCard>
        <UiCard header="服务告警与日报">
          {toggle("service", "启动与异常重启")}
          {toggle("update", "版本更新", "通知升级成功、失败或回滚")}
          {toggle("disk", "磁盘空间不足", "数据盘可用空间低于 10%")}
          {toggle("backup", "自动备份最终失败")}
          {toggle("daily", "每日访问报告", "北京时间 08:00 汇总近 24 小时")}
        </UiCard>
        <UiCard header="Telegram 通知">
          {toggle("alerts", "异常登录提醒")}
          {toggle(
            "notify",
            "Telegram 监控通知",
            "接收已开启的监控、服务告警和日报",
          )}
          {monitor.notify &&
            toggle("no_recovery", "恢复通知", "异常解除后发送一次提醒")}
        </UiCard>
        <UiCard header="自动备份">
          {toggle("telegram", "Telegram 自动备份", "发送加密备份到指定私聊")}
          {toggle("email", "邮件自动备份", "通过 SMTP 发送加密附件")}
        </UiCard>
      </div>
      {telegram && (
        <UiCard header="Telegram 机器人">
          {" "}
          <p className="ao-muted">
            在 Telegram 通过 @BotFather
            创建专用机器人。每位收件人先私聊机器人发送 /start。填写正整数私聊
            Chat ID，不能填写用户名或群组 ID。
          </p>
          <div className="ao-grid">
            <Field
              label="Bot Token"
              id="bot-token"
              secret
              value={token}
              change={setToken}
              placeholder={placeholder(data.has_bot)}
            />
            {(o.alerts || monitor.notify) &&
              field("alert_id", "提醒接收人 Chat ID", "例如 123456789")}
            {o.telegram &&
              field("backup_id", "备份接收人 Chat ID", "可以与提醒接收人不同")}
          </div>
        </UiCard>
      )}
      {o.email && (
        <UiCard header="发件邮箱">
          {" "}
          <p className="ao-muted">
            使用支持加密连接的公网 SMTP 服务。请在邮箱中开启 SMTP
            并申请授权码。备份过大时可能超出邮箱附件限制。
          </p>
          <div className="ao-grid">
            {field("host", "SMTP 服务器", "例如 smtp.example.com")}
            <Pick
              label="连接方式"
              value={String(o.port)}
              change={(v) => set("port", Number(v))}
              options={[
                ["465", "465 · TLS"],
                ["587", "587 · STARTTLS"],
              ]}
            />
            {field("username", "SMTP 用户名", "通常是完整邮箱地址")}
            <Field
              label="SMTP 授权码"
              id="smtp-password"
              secret
              value={smtp}
              change={setSMTP}
              placeholder={placeholder(data.has_smtp)}
            />
            {field("from", "发件邮箱", "backup@example.com")}
            {field("to", "收件邮箱", "admin@example.com")}
          </div>
        </UiCard>
      )}
      {enabled && (
        <UiCard header="每日加密备份">
          <div className="ao-grid">
            {field("at", "每天发送时间（北京时间）", "03:00")}
            <Field
              id="scheduled-pass"
              label="独立备份密码"
              secret
              value={password}
              change={setPassword}
              placeholder={placeholder(data.has_password)}
            />
            <Field
              id="scheduled-confirm"
              label="确认备份密码"
              secret
              value={again}
              change={setAgain}
              placeholder={placeholder(data.has_password)}
            />
          </div>
          <p className="ao-muted">
            请使用至少 12 个字符的独立密码。备份包含站点、DNS
            凭据和证书。只发送加密 .gwb
            文件，不附带密码。请将密码单独保存，换机后在“备份与恢复”中导入。
          </p>
          <div className="ao-actions access-actions">
            <UiButton
              id="send-backup"
              disabled={dirty || busy || data.running}
              onClick={() => setAction("send")}
            >
              立即发送备份
            </UiButton>
          </div>
        </UiCard>
      )}

      {(hasChecks || Object.values(monitor).some(Boolean)) && (
        <UiCard header="监控状态">
          <HealthSummary disabled={dirty || busy || !hasChecks} />
        </UiCard>
      )}
      {(telegram || o.email) && (
        <UiCard header="发送记录">
          {[
            ["alerts", "异常登录提醒", o.alerts],
            ["monitor", "Telegram 监控通知", monitor.notify],
            ["telegram", "Telegram 备份", o.telegram],
            ["email", "邮件备份", o.email],
          ].map(([channel, title, on]) => {
            if (!on) return null;
            const result = data.results?.[channel];
            return (
              <div className="security-row delivery-result" key={channel}>
                <div>
                  <strong>{title}</strong>
                  <div
                    className={
                      result && !result.success
                        ? "delivery-error"
                        : "setting-hint"
                    }
                  >
                    {result
                      ? dateLabel(result.at) + " · " + result.message
                      : "暂无记录"}
                  </div>
                </div>
                <UiButton
                  disabled={busy || data.running || dirty}
                  onClick={() => test(channel)}
                >
                  发送测试消息
                </UiButton>
              </div>
            );
          })}
        </UiCard>
      )}
      <div className="settings-save">
        <span>
          {data.running
            ? "正在发送…"
            : dirty
              ? "有未保存的更改"
              : monitor.notify
                ? "监控通知已启用"
                : "监控结果仅保存在本机"}
        </span>
        <UiButton
          type="primary"
          id="save-delivery"
          disabled={data.running || busy || !dirty}
          onClick={() => setAction("save")}
        >
          保存设置
        </UiButton>
      </div>
      {action && (
        <Popup
          title={
            action === "save" ? "确认通知与备份设置" : "确认立即发送加密备份"
          }
          close={() => {
            setAction("");
            setAuth({});
          }}
          busy={busy}
          submit={submit}
          label={action === "save" ? "确认保存" : "确认发送"}
        >
          {action === "save" && (o.alerts || monitor.notify) && (
            <p>已开启的提醒将发给 Telegram 用户 {o.alert_id}。</p>
          )}
          {enabled && (
            <p>
              加密备份将发送至{" "}
              {[o.telegram && "Telegram 用户 " + o.backup_id, o.email && o.to]
                .filter(Boolean)
                .join("、")}
              。请核对收件人，并确认已单独保存备份密码。
            </p>
          )}
          <AuthFields value={auth} change={setAuth} mfa={mfa} />
        </Popup>
      )}
    </>
  );
}
