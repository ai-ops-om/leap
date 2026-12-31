import React, { useState, useRef } from "react";
import { Security, OTPField, AuthFields } from "./Security";
import AdminAccess from "./AdminAccess";
import Delivery from "./Delivery";
import ResourceLandingHeader from "../src/components/ResourceLandingHeader";
import { C } from "../src/kube-design/controls";
import {
  UiAlert,
  UiButton,
  UiCard,
  UiDialog,
  UiForm,
  UiFormItem,
  UiInput,
  UiMessage,
  UiSelect,
  UiOption,
  UiTable,
  UiTableColumn,
  UiRowActions,
  UiDropdownItem,
  UiPageHeader,
} from "../src/ui";
import {
  api,
  address,
  dnsProviders,
  providerName,
  notify,
  confirmAction,
} from "./api";
export function useTask() {
  const [busy, setBusy] = useState(false),
    lock = useRef(false);
  async function run(fn) {
    if (lock.current) return;
    lock.current = true;
    setBusy(true);
    try {
      await fn();
    } catch (e) {
      notify(e);
    } finally {
      lock.current = false;
      setBusy(false);
    }
  }
  return [busy, run];
}
export function Field({ label, value, change, help, secret, ...props }) {
  return (
    <UiFormItem label={label}>
      <UiInput
        modelValue={value}
        onUpdateModelValue={change}
        type={secret ? "password" : "text"}
        showPassword={secret}
        autoComplete={secret ? "new-password" : "off"}
        {...props}
      />
      {help && <p className="ao-muted">{help}</p>}
    </UiFormItem>
  );
}
export function Pick({ label, value, change, options, ...props }) {
  return (
    <UiFormItem label={label}>
      <UiSelect
        modelValue={value}
        onUpdateModelValue={change}
        aria-label={label}
        {...props}
      >
        {options.map(([id, name]) => (
          <UiOption key={id} value={id} label={name} />
        ))}
      </UiSelect>
    </UiFormItem>
  );
}
export function Popup({
  title,
  close,
  busy,
  submit,
  label = "保存",
  children,
  width = 520,
  icon = "pen",
}) {
  return (
    <UiDialog
      modelValue
      title={title}
      headerIconName={icon}
      className="ao-dialog"
      width={width}
      closeOnClickModal={false}
      beforeClose={(done) => {
        if (!busy) done();
      }}
      onClose={close}
      footer={
        <>
          <UiButton disabled={busy} onClick={close}>
            取消
          </UiButton>
          {submit && (
            <UiButton
              id="save-dialog"
              type="primary"
              loading={busy}
              onClick={submit}
            >
              {label}
            </UiButton>
          )}
        </>
      }
    >
      <UiForm
        disabled={busy}
        onSubmit={(e) => {
          e.preventDefault();
          submit?.();
        }}
      >
        {children}
      </UiForm>
    </UiDialog>
  );
}
function Section({ title, description, icon, children }) {
  return (
    <section className="ao-workspace gateway-page">
      <UiPageHeader
        className="console-section-masthead"
        iconName={icon}
        iconSize={30}
      >
        <div>
          <h1>{title}</h1>
          <p>{description}</p>
        </div>
      </UiPageHeader>
      {children}
    </section>
  );
}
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
function Backup({ model, reload }) {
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
function AccountDialog({ account, close, reload }) {
  const [name, setName] = useState(account?.name || ""),
    [provider, setProvider] = useState(account?.provider || "cloudflare"),
    [credentials, setCredentials] = useState({}),
    [busy, run] = useTask();
  const save = () =>
    run(async () => {
      const saved = await api(
        "accounts" + (account ? "/" + account.id : ""),
        account ? "PUT" : "POST",
        {
          name,
          provider,
          credentials: Object.values(credentials).some((v) => v.trim())
            ? credentials
            : {},
        },
      );
      await reload();
      close();
      UiMessage.success("已连接，可管理 " + saved.zones.length + " 个域名");
    });
  return (
    <Popup
      title={account ? "修改 DNS 凭据" : "添加 DNS 账号"}
      submit={save}
      close={close}
      busy={busy}
      label="测试连接并保存"
    >
      <Field
        label="账号备注"
        id="name"
        value={name}
        change={setName}
        placeholder="例如 公司域名"
      />
      <Pick
        label="域名解析服务商"
        value={provider}
        disabled={!!account}
        change={(v) => {
          setProvider(v);
          setCredentials({});
        }}
        options={Object.entries(dnsProviders).map(([key, spec]) => [
          key,
          spec.name,
        ])}
      />
      {dnsProviders[provider].fields.map(
        ([key, label, secret, placeholder]) => (
          <Field
            key={provider + key}
            id={key}
            label={label}
            secret={secret}
            placeholder={
              placeholder || (secret ? "请输入密钥" : "请输入 " + label)
            }
            value={credentials[key] || ""}
            change={(value) =>
              setCredentials((prev) => ({ ...prev, [key]: value }))
            }
          />
        ),
      )}
      <p>
        {dnsProviders[provider].url && (
          <a
            className="console-link"
            href={dnsProviders[provider].url}
            target="_blank"
            rel="noreferrer"
          >
            打开密钥管理{" "}
          </a>
        )}
        {dnsProviders[provider].hint}
      </p>
      {account && (
        <p>所有连接信息留空可保留原凭据。如需更换，请重新填写整组信息。</p>
      )}
      <UiAlert
        closable={false}
        title="连接时只读取托管域名，验证通过后凭据加密保存在本机。"
      />
    </Popup>
  );
}
function Cleanup({ account, close }) {
  const [domain, setDomain] = useState(""),
    [plan, setPlan] = useState(null),
    [busy, run] = useTask();
  const submit = () =>
    run(async () => {
      const result = await api(
        "accounts/" + account.id + "/cleanup",
        "POST",
        plan || { domain },
      );
      if (plan) {
        close();
        UiMessage.success("已确认删除遗留解析");
      } else if (result.records.length) setPlan(result);
      else UiMessage.info("未查到需要清理的记录");
    });
  return (
    <Popup
      title={plan ? "核对要删除的记录" : "清理遗留解析"}
      busy={busy}
      close={close}
      submit={submit}
      label={plan ? "确认删除这些记录" : "查询记录"}
    >
      {plan ? (
        <>
          <UiAlert
            title="请确认该域名已经停止使用，以下解析将被删除。"
            type="warning"
            closable={false}
          />
          {plan.records.map((r) => (
            <p key={r.id}>
              {plan.domain}　{r.type}　{r.value}
            </p>
          ))}
        </>
      ) : (
        <Field
          label="已移除站点的完整域名"
          value={domain}
          change={setDomain}
          help="仅用于旧版中已经移除的站点。先查询指向本机的记录，确认后才会删除。"
        />
      )}
    </Popup>
  );
}
export function Accounts({ model, reload }) {
  const [editor, setEditor] = useState(null),
    [cleanup, setCleanup] = useState(null),
    [busy, run] = useTask();
  const act = (action, row) =>
    run(async () => {
      if (action === "edit") setEditor(row);
      else if (action === "cleanup") setCleanup(row);
      else if (action === "test") {
        const zones = await api("accounts/" + row.id + "/zones");
        UiMessage.success("连接正常，可管理 " + zones.length + " 个域名");
      } else if (action === "delete") {
        await confirmAction(
          "删除 DNS 账号“" + row.name + "”？已有站点使用的账号无法删除。",
          "删除账号",
          "删除",
        );
        await api("accounts/" + row.id, "DELETE");
        await reload();
      }
    });
  return (
    <Section
      title="DNS 账号"
      icon="link"
      description="连接实际托管域名解析的服务商，创建站点时只能选择该账号的域名。"
    >
      <UiTable
        data={model.accounts}
        rowKey="id"
        className="ao-table"
        emptyText="暂无 DNS 账号"
        toolbarActions={
          <>
            <C.Button
              variant="icon"
              iconName="refresh"
              ariaLabel="刷新"
              onClick={reload}
            />
            <UiButton
              id="add-account"
              type="primary"
              onClick={() => setEditor({})}
            >
              添加 DNS 账号
            </UiButton>
          </>
        }
      >
        <UiTableColumn label="账号备注" prop="name" />
        <UiTableColumn
          label="服务商"
          children={({ row }) => providerName(row.provider)}
        />
        <UiTableColumn
          label="关联站点"
          children={({ row }) =>
            model.sites.filter((s) => s.account_id === row.id).length
          }
        />
        <UiTableColumn
          label="操作"
          width={100}
          children={({ row }) => (
            <UiRowActions
              label={row.name + " 操作"}
              onCommand={(v) => act(v, row)}
            >
              <UiDropdownItem command="edit">修改凭据</UiDropdownItem>
              <UiDropdownItem command="test">测试连接</UiDropdownItem>
              <UiDropdownItem command="cleanup">清理遗留解析</UiDropdownItem>
              <UiDropdownItem command="delete" disabled={busy}>
                删除
              </UiDropdownItem>
            </UiRowActions>
          )}
        />
      </UiTable>
      {editor && (
        <AccountDialog
          account={editor.id ? editor : null}
          close={() => setEditor(null)}
          reload={reload}
        />
      )}
      {cleanup && <Cleanup account={cleanup} close={() => setCleanup(null)} />}
    </Section>
  );
}
