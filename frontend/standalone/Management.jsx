import React, { useState } from "react";
import { Security, OTPField } from "./Security";
import AdminAccess from "./AdminAccess";
import Delivery from "./Delivery";
import Backup from "./Backup";
import ResourceLandingHeader from "../src/components/ResourceLandingHeader";
import { UiButton, UiForm, UiMessage, UiCard, UiAlert } from "../src/ui";
import { api, address, confirmAction } from "./api";
import { Field, useTask } from "./Forms";
export function Settings(props) {
  const backup = props.view === "backup";
  return (
    <section className="ao-workspace console-page gateway-page">
      <ResourceLandingHeader
        view={props.view}
        label="设置"
        title="服务器设置"
        description={
          props.view === "access"
            ? "绑定后台 HTTPS 域名，设置登录时使用的安全入口。"
            : props.view === "security"
              ? "管理二步验证、登录会话和安全提醒。"
              : props.view === "delivery"
                ? "设置 Telegram 登录提醒和自动备份，可同时使用邮件附件。"
                : backup
                  ? "备份或恢复站点、分组、DNS 账号和证书。登录密码和服务器 IP 保持不变。"
                  : "管理本机的公网地址与管理员登录密码。"
        }
        iconName="settings"
        tabs={[
          { id: "settings", label: "基本设置", route: "settings" },
          { id: "access", label: "后台访问", route: "access" },
          { id: "security", label: "安全与设备", route: "security" },
          { id: "backup", label: "备份与恢复", route: "backup" },
          { id: "delivery", label: "通知与自动备份", route: "delivery" },
        ]}
      />
      {["security", "delivery", "backup"].includes(props.view) &&
        !window.isSecureContext && (
          <UiAlert
            type="warning"
            closable={false}
            title="当前连接未加密。请通过 HTTPS 管理地址配置验证器、密钥和备份。"
          />
        )}
      {props.view === "access" ? (
        <AdminAccess {...props} />
      ) : props.view === "security" ? (
        <Security {...props} />
      ) : props.view === "delivery" ? (
        <Delivery />
      ) : backup ? (
        <Backup {...props} />
      ) : (
        <ServerSettings {...props} />
      )}
    </section>
  );
}
function ServerSettings({ model, reload }) {
  const [otp, setOTP] = useState(""),
    [ipv4, set4] = useState(model.settings.ipv4),
    [ipv6, set6] = useState(model.settings.ipv6),
    [old, setOld] = useState(""),
    [pass, setPass] = useState(""),
    [again, setAgain] = useState(""),
    [busy, run] = useTask();
  const save = () =>
    run(async () => {
      if (
        model.sites.length &&
        address(model.settings) !== address({ ipv4, ipv6 })
      )
        await confirmAction(
          "修改后请前往站点管理同步解析。",
          "确认修改服务器 IP",
        );
      await api("settings", "PUT", { ipv4, ipv6 });
      await reload();
      UiMessage.success("服务器 IP 已保存");
    });
  const change = () =>
    run(async () => {
      if (pass !== again) throw Error("两次新密码不一致");
      await api("password", "PUT", { old, password: pass, otp });
      setOTP("");
      setOld("");
      setPass("");
      setAgain("");
      UiMessage.success("密码已修改，其他会话已退出");
    });
  return (
    <>
      <UiCard header="服务器公网 IP">
        <UiForm
          id="ip-form"
          disabled={busy}
          onSubmit={(e) => {
            e.preventDefault();
            save();
          }}
        >
          <div className="ao-grid">
            <Field id="ipv4" label="公网 IPv4" value={ipv4} change={set4} />
            <Field
              id="ipv6"
              label="公网 IPv6（可选）"
              value={ipv6}
              change={set6}
            />
          </div>
          <p className="ao-muted">
            自动识别通过 ipify 查询出口
            IP，请与云服务器控制台对照后保存。修改后请到站点管理同步解析。
          </p>
          <div className="ao-actions">
            <UiButton
              onClick={() =>
                run(async () => {
                  const ip = await api("discover", "POST");
                  if (ip.ipv4) set4(ip.ipv4);
                  if (ip.ipv6) set6(ip.ipv6);
                })
              }
            >
              自动识别 IP
            </UiButton>
            <UiButton type="primary" nativeType="submit" loading={busy}>
              确认并保存
            </UiButton>
          </div>
        </UiForm>
      </UiCard>
      <UiCard header="修改登录密码">
        <UiForm
          disabled={busy}
          onSubmit={(e) => {
            e.preventDefault();
            change();
          }}
        >
          <Field label="当前密码" value={old} change={setOld} secret />
          {model.mfa && <OTPField value={otp} change={setOTP} />}
          <Field
            label="新密码"
            placeholder="至少 12 个字符"
            value={pass}
            change={setPass}
            secret
          />
          <Field label="确认新密码" value={again} change={setAgain} secret />
          <UiButton nativeType="submit" type="primary" loading={busy}>
            保存新密码
          </UiButton>
        </UiForm>
      </UiCard>
    </>
  );
}
