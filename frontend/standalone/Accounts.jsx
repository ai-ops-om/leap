import React, { useState } from "react";
import { C } from "../src/kube-design/controls";
import {
  UiPageHeader,
  UiAlert,
  UiButton,
  UiTable,
  UiTableColumn,
  UiRowActions,
  UiDropdownItem,
  UiMessage,
} from "../src/ui";
import { api, confirmAction, dnsProviders, providerName } from "./api";
import { Field, Pick, Popup, useTask } from "./Forms";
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
