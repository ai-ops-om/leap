import React, { useState, useRef } from "react";
import { UiButton, UiCard, UiForm, UiFormItem, UiMessage } from "../src/ui";
import { api, address, confirmAction } from "./api";
import { Field, useTask } from "./Forms";
import { AuthFields, OTPField } from "./Security";
export default function Backup({ model, reload }) {
  const [pass, setPass] = useState(""),
    [again, setAgain] = useState(""),
    [busy, run] = useTask();
  const [auth, setAuth] = useState({}),
    [otp, setOTP] = useState(""),
    [backupPassword, setBackupPassword] = useState(""),
    [current, setCurrent] = useState(""),
    [file, setFile] = useState(null),
    [restored, setRestored] = useState(false);
  const picker = useRef(null);
  const restore = () =>
    run(async () => {
      if (!file) throw Error("请选择 .gwb 备份文件");
      if (!backupPassword || !current)
        throw Error("请输入备份密码和本机管理员密码");
      await confirmAction(
        "这会替换本机的 " +
          model.sites.length +
          " 个站点、" +
          model.accounts.length +
          " 个 DNS 账号、站点分组和证书。现有站点将停止提供跳转，恢复的站点需要同步解析后才能启用。请先备份需要保留的数据。",
        "确认恢复备份？",
        "确认恢复",
      );
      const form = new FormData();
      form.set("backup", file);
      form.set("backup_password", backupPassword);
      form.set("current_password", current);
      form.set("otp", otp);
      form.set("confirm", "replace");
      await api("restore", "POST", form);
      setCurrent("");
      setOTP("");
      setFile(null);
      picker.current.value = "";
      setBackupPassword("");
      setRestored(true);
      await reload();
    });
  const download = () =>
    run(async () => {
      if (pass !== again) throw Error("两次备份密码不一致");
      const blob = await api("backup", "POST", { password: pass, ...auth });
      setAuth({});
      const a = document.createElement("a");
      a.href = URL.createObjectURL(blob);
      a.download =
        "gateway-backup-" + new Date().toISOString().slice(0, 10) + ".gwb";
      a.click();
      setTimeout(() => URL.revokeObjectURL(a.href), 5000);
      setPass("");
      setAgain("");
      UiMessage.success("请保存好备份文件和备份密码");
    });
  return (
    <>
      <UiCard header="备份这台机器">
        <UiForm
          disabled={busy}
          onSubmit={(e) => {
            e.preventDefault();
            download();
          }}
        >
          <div className="ao-grid">
            <Field
              label="备份密码"
              id="backup-password"
              secret
              value={pass}
              change={setPass}
              placeholder="至少 12 个字符"
            />
            <Field
              label="确认备份密码"
              id="backup-confirm"
              secret
              value={again}
              change={setAgain}
            />
          </div>
          <AuthFields value={auth} change={setAuth} mfa={model.mfa} />
          <p>
            密码与文件请分开保管，丢失密码将无法恢复。
            <a href="#delivery" className="security-summary-link">
              设置 Telegram 或邮件自动备份
            </a>
          </p>
          <UiButton
            id="download-backup"
            type="primary"
            nativeType="submit"
            loading={busy}
          >
            下载加密备份
          </UiButton>
        </UiForm>
      </UiCard>
      <UiCard header="从备份恢复">
        <UiForm
          id="restore-form"
          disabled={busy}
          onSubmit={(e) => {
            e.preventDefault();
            restore();
          }}
        >
          <p>
            恢复后保留本机公网 IP（{address(model.settings) || "尚未设置"}
            ），不会自动修改 DNS 解析。恢复前建议先下载当前备份。
          </p>
          <UiFormItem label="加密备份文件（.gwb）">
            <input
              ref={picker}
              type="file"
              hidden
              id="backup"
              accept=".gwb"
              disabled={busy}
              onChange={(e) => {
                setFile(e.target.files[0]);
                setRestored(false);
              }}
            />
            <div className="backup-picker">
              <UiButton
                id="choose-backup"
                nativeType="button"
                disabled={busy}
                onClick={() => picker.current?.click()}
              >
                {file ? "重新选择" : "选择文件"}
              </UiButton>
              <span role="status" title={file?.name}>
                {file?.name || "未选择任何文件"}
              </span>
            </div>
          </UiFormItem>
          <div className="ao-grid">
            <Field
              id="backup_password"
              label="备份密码"
              placeholder="下载备份时设置的密码"
              secret
              value={backupPassword}
              change={setBackupPassword}
            />
            <Field
              id="current_password"
              label="本机管理员密码"
              placeholder="当前登录密码"
              secret
              value={current}
              change={setCurrent}
              autoComplete="current-password"
            />
          </div>
          {model.mfa && <OTPField value={otp} change={setOTP} />}
          <UiButton
            type="primary"
            id="restore-backup"
            nativeType="submit"
            loading={busy}
          >
            恢复备份
          </UiButton>
        </UiForm>
        {restored && (
          <div className="local-restored" role="status">
            <strong>备份已恢复</strong>
            <span>请核对本机 IP，再到站点管理同步解析。</span>
            <a className="console-link" href="#settings">
              核对 IP
            </a>
            <a className="console-link" href="#sites">
              前往站点管理
            </a>
          </div>
        )}
      </UiCard>
    </>
  );
}
