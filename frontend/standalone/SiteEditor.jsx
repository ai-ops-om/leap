import React, { useEffect, useState } from "react";
import TargetRowsEditor from "../src/components/TargetRowsEditor";
import {
  UiInput,
  UiTabs,
  UiTabPane,
  UiFormItem,
  UiAlert,
  UiCheckbox,
  UiButton,
} from "../src/ui";
import { api, lines, address, providerName } from "./api";
import { Field, Pick, Popup, useTask } from "./Management";

function targetParts(value) {
  const m = value.match(/^(https?):\/\/(.*)$/i);
  return {
    protocol: m?.[1].toLowerCase() === "http" ? "http://" : "https://",
    address: m ? m[2] : value,
  };
}
function rowURLs(rows) {
  return rows
    .filter((row) => row.address.trim())
    .map((row) => {
      const v = row.address.trim();
      return /^[a-z][\w+.-]*:\/\//i.test(v) ? v : row.protocol + v;
    });
}
function domainFor(raw, zone) {
  if (!zone) throw Error("请选择当前账号托管的主域名");
  const label = raw.toLowerCase().trim();
  if (!/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(label))
    throw Error(
      "只能填写一段子域名前缀，例如 go。请勿输入其他域名、路径或多级前缀。",
    );
  return label + "." + zone;
}
export default function SiteEditor({ model, old, group, close, done }) {
  const [account, setAccount] = useState(
      old?.account_id || model.accounts[0]?.id || "",
    ),
    [zones, setZones] = useState([]),
    [zoneID, setZone] = useState(""),
    [loading, setLoading] = useState(true),
    [error, setError] = useState(""),
    [retry, setRetry] = useState(0);
  const [groupID, setGroup] = useState(
      old?.group_id ?? (group === "ungrouped" ? "" : group),
    ),
    [custom, setCustom] = useState(!!old && old.domain !== old.zone.name),
    [prefix, setPrefix] = useState(
      old && old.domain !== old.zone.name
        ? old.domain.slice(0, -old.zone.name.length - 1)
        : "",
    );
  const [rows, setRows] = useState(
      (old?.targets?.length ? old.targets : [""]).map(targetParts),
    ),
    [mode, setMode] = useState("rows"),
    [text, setText] = useState(""),
    [fallback, setFallback] = useState((old?.fallback?.urls || []).join("\n")),
    [source, setSource] = useState(old?.fallback?.source || ""),
    [enabled, setEnabled] = useState(old?.enabled ?? true),
    [busy, run] = useTask();
  const host = zones.find((z) => z.id === zoneID)?.name || "";
  useEffect(() => {
    let stale = false;
    setLoading(true);
    setZones([]);
    setZone("");
    setError("");
    api("accounts/" + encodeURIComponent(account) + "/zones")
      .then((result) => {
        if (stale) return;
        if (!result.length) throw Error("未找到可用主域名，请核对账号授权");
        if (
          old &&
          !result.some((z) => z.id === old.zone.id && z.name === old.zone.name)
        )
          throw Error("该账号已不再托管此域名，请核对 DNS 账号");
        setZones(result);
        setZone(old?.zone.id || (result.length === 1 ? result[0].id : ""));
      })
      .catch((e) => {
        if (!stale) setError(e.message);
      })
      .finally(() => {
        if (!stale) setLoading(false);
      });
    return () => {
      stale = true;
    };
  }, [account, retry]);
  const sync = enabled && (!old || !old.enabled || old.dns_status !== "ready");
  const save = () =>
    run(async () => {
      if (!host || loading) throw Error("请选择当前 DNS 账号已托管的主域名");
      const site = await api(
        "sites" + (old ? "/" + old.id : ""),
        old ? "PUT" : "POST",
        {
          domain: custom ? domainFor(prefix, host) : host,
          targets: mode === "text" ? lines(text) : rowURLs(rows),
          fallback: { urls: lines(fallback), source },
          zone: { id: zoneID },
          account_id: account,
          group_id: groupID,
          enabled,
        },
      );
      await done(
        site.enabled && site.dns_status !== "ready"
          ? [site.domain + "　" + site.message]
          : [],
      );
    });
  return (
    <Popup
      title={old ? "编辑站点" : "新建站点"}
      width={780}
      busy={busy}
      close={close}
      submit={save}
      label={sync ? "保存并同步解析" : "保存"}
      icon="network-duotone"
    >
      <div className="ao-grid">
        <Pick
          label="DNS 账号"
          value={account}
          change={(v) => {
            setAccount(v);
            setZone("");
          }}
          disabled={!!old || busy}
          options={model.accounts.map((a) => [
            a.id,
            a.name + " · " + providerName(a.provider),
          ])}
        />
        <Pick
          label="已托管的主域名"
          value={zoneID}
          change={setZone}
          options={zones.map((z) => [z.id, z.name])}
          filterable
          disabled={loading || !!old || busy}
          placeholder={loading ? "正在读取域名…" : "请选择主域名"}
        />
        <Pick
          label="站点分组"
          value={groupID}
          change={setGroup}
          options={[["", "未分组"], ...model.groups.map((g) => [g.id, g.name])]}
        />
      </div>
      {error && (
        <UiAlert type="error" title={error} closable={false}>
          <UiButton onClick={() => setRetry(retry + 1)}>重新读取</UiButton>
        </UiAlert>
      )}
      <UiFormItem label="入口域名">
        <UiCheckbox
          label="添加二级域名"
          modelValue={custom}
          disabled={!!old || busy}
          onUpdateModelValue={setCustom}
        />
        {custom && (
          <div className="local-prefix">
            <UiInput
              id="prefix"
              aria-label="二级域名前缀"
              placeholder="只填前缀，例如 go"
              modelValue={prefix}
              onUpdateModelValue={setPrefix}
              disabled={!!old}
              maxLength={63}
            />
            <strong>.{host || "请选择主域名"}</strong>
          </div>
        )}
        <p className="ao-muted">
          访客访问的完整域名　
          <strong id="domain-preview">
            {host
              ? (custom ? (prefix.trim() || "…") + "." : "") + host
              : "请选择主域名"}
          </strong>
        </p>
      </UiFormItem>
      <UiTabs
        modelValue={mode}
        onUpdateModelValue={(v) => {
          if (v === mode) return;
          if (v === "text") setText(rowURLs(rows).join("\n"));
          else
            setRows((lines(text).length ? lines(text) : [""]).map(targetParts));
          setMode(v);
        }}
      >
        <UiTabPane name="rows" label="逐个配置" />
        <UiTabPane name="text" label="文本配置" />
      </UiTabs>
      {mode === "rows" ? (
        <TargetRowsEditor modelValue={rows} onUpdateModelValue={setRows} />
      ) : (
        <UiInput
          type="textarea"
          id="target-text"
          aria-label="跳转目标"
          rows={6}
          modelValue={text}
          onUpdateModelValue={setText}
          placeholder="一行一个目标地址，未写协议时默认 HTTPS"
        />
      )}
      <p className="ao-muted">
        访客点击“点击进入”后按顺序探测目标。新建同名站点会追加不同目标，编辑时替换目标。留空不跳转。
      </p>
      <Field
        id="fallback-urls"
        label="兜底地址（可选，每行一个，最多 8 个）"
        type="textarea"
        rows={3}
        value={fallback}
        change={setFallback}
        placeholder="https://fallback.example.com"
      />
      <Pick
        label="选择已有站点作为兜底（可选）"
        value={source}
        change={setSource}
        options={[
          ["", "不使用其他站点"],
          ...model.sites
            .filter((s) => s.id !== old?.id)
            .map((s) => [s.domain, s.domain]),
        ]}
        filterable
      />
      <p className="ao-muted">
        普通目标全部探测失败后才尝试兜底地址。引用已有站点时会进入该站点的入口页。
      </p>
      <div className="ao-actions">
        <UiCheckbox
          label="启用站点"
          modelValue={enabled}
          onUpdateModelValue={setEnabled}
        />
        {!model.http_only && (
          <span className="ao-muted">
            解析生效后，首次 HTTPS 访问会自动验证域名并申请证书。
          </span>
        )}
      </div>
      <UiAlert
        title={
          sync
            ? `将入口域名解析到 ${address(model.settings) || "尚未设置的服务器 IP"}。已有单条默认 IP 记录将被更新，Cloudflare 使用仅 DNS 模式。`
            : "仅保存本机配置，已有 DNS 记录保留。"
        }
        closable={false}
      />
    </Popup>
  );
}
