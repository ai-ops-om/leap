import React, { useState } from "react";
import { UiAlert, UiButton, UiMessage } from "../src/ui";
import { Field, Pick, Popup, useTask } from "./Forms";
import { api, confirmAction, lines, dateLabel } from "./api";
import { useSecurityData } from "./Security";

export function BatchTargets({ items, revision, close, done }) {
  const [mode, setMode] = useState("append"),
    [text, setText] = useState(""),
    [busy, run] = useTask();
  function submit() {
    run(async () => {
      const targets = lines(text);
      if (!targets.length) throw Error("请至少填写一个跳转目标");
      if (mode === "replace")
        await confirmAction(
          "所选站点的主跳转目标将全部替换。兜底地址和 DNS 解析保持不变。",
          "替换 " + items.length + " 个站点的目标？",
          "确认替换",
        );
      await api("batch", "POST", {
        action: "targets",
        mode,
        targets,
        revision,
        ids: items.map((s) => s.id),
      });
      await done();
    });
  }
  return (
    <Popup
      title="批量修改跳转目标"
      busy={busy}
      close={close}
      submit={submit}
      width={640}
    >
      <p className="access-url">
        已选择 {items.length} 个站点 · {items.map((v) => v.domain).join("、")}
      </p>
      <Pick
        label="修改方式"
        value={mode}
        change={setMode}
        options={[
          ["append", "追加到现有目标之后"],
          ["replace", "替换全部主目标"],
        ]}
      />
      <Field
        type="textarea"
        id="batch-targets"
        rows={6}
        label="跳转目标"
        placeholder="每行一个网址，按顺序保存"
        value={text}
        change={setText}
        help="重复地址自动合并。任一站点校验失败时，整批都不会修改。"
      />
    </Popup>
  );
}

export function History({ site, model, close, done }) {
  const { data, error } = useSecurityData(
    "sites/" + encodeURIComponent(site.id) + "/history",
    60000,
  );
  const [busy, run] = useTask();
  function config(v) {
    const group = v.group_id
      ? model.groups.find((g) => g.id === v.group_id)?.name || "原分组已删除"
      : "未分组";
    const fallback = [...(v.fallback?.urls || []), v.fallback?.source].filter(
      Boolean,
    );
    return (
      <div className="access-url">
        <p>
          {v.enabled ? "已启用" : "已停用"} · {group}
        </p>
        <p>主目标　{v.targets?.join(" → ") || "无"}</p>
        <p>兜底　{fallback.join(" → ") || "无"}</p>
      </div>
    );
  }
  const restore = (v) =>
    run(async () => {
      await confirmAction(
        "恢复跳转目标、兜底、分组和启停状态，保留当前 DNS 解析。当前配置会存入历史记录。",
        "回滚 " + site.domain + " 到 " + dateLabel(v.at) + "？",
        "确认回滚",
      );
      await api("sites/" + encodeURIComponent(site.id) + "/history", "POST", {
        id: v.id,
        revision: data.revision,
      });
      await done();
    });
  return (
    <Popup title="配置历史" width={690} busy={busy} close={close}>
      <strong>{site.domain}</strong>
      {error && <UiAlert type="error" title={error} closable={false} />}
      {data && (
        <>
          <div className="access-preview">
            <strong>当前配置</strong>
            {config(data.current)}
          </div>
          <p className="ao-muted">
            {data.versions?.length
              ? "本机保留最近 20 个历史版本。"
              : "暂无历史版本，修改站点后会自动保存上一个版本。"}
          </p>
          {data.versions?.map((v) => (
            <div key={v.id} className="delivery-result">
              <div className="security-row">
                <strong>{dateLabel(v.at)}</strong>
                <UiButton disabled={busy} onClick={() => restore(v)}>
                  回滚到此版本
                </UiButton>
              </div>
              {config(v)}
            </div>
          ))}
        </>
      )}
    </Popup>
  );
}

export function Health({ site, close }) {
  const { data, error } = useSecurityData(
    "health?domain=" + encodeURIComponent(site.domain),
    10000,
  );
  const v = data?.result;
  return (
    <Popup title="健康检查" width={620} close={close}>
      <strong className="access-url">{site.domain}</strong>
      {error && <UiAlert type="error" title={error} closable={false} />}
      {!site.enabled ? (
        <p>站点已停用，暂停检查。</p>
      ) : data?.available ? (
        <div>
          <p className="ao-muted">上次检查 {dateLabel(v.checked)}</p>
          {v.dns && <p>DNS 解析　{v.dns}</p>}
          {v.certificate && <p>HTTPS 证书　{v.certificate}</p>}
          {v.registration && (
            <p>
              域名注册 · {v.root}　{v.registration}
            </p>
          )}
          {v.targets?.map((t, i) => (
            <p key={i}>{t}</p>
          ))}
          {Object.values(v.problems || {}).map((x) => (
            <UiAlert key={x} type="warning" title={x} closable={false} />
          ))}
        </div>
      ) : (
        <p>
          {data?.running
            ? "正在检查…"
            : "暂无检测结果。请确认已开启监控并等待下一轮检查。"}
        </p>
      )}
      <a className="security-summary-link" href="#delivery" onClick={close}>
        通知与自动备份
      </a>
    </Popup>
  );
}

const labels = {
  dns: "DNS 解析",
  certificate: "证书到期",
  issuer: "证书签发或续签",
  targets: "目标不可用",
  expiry: "域名到期",
  disk: "磁盘空间",
  backup: "自动备份",
  update: "版本更新",
};
export function HealthSummary({ disabled }) {
  const { data, error, load } = useSecurityData("health", 10000);
  const [busy, run] = useTask();
  if (!data)
    return error ? (
      <UiAlert type="error" title={error} closable={false} />
    ) : null;
  const issues = Object.entries(data.issues || {});
  const scan = () =>
    run(async () => {
      await api("health", "POST");
      UiMessage.success("已开始检查");
      await load();
    });
  return (
    <>
      <div className="security-row">
        <span>
          {data.running
            ? "正在检查…"
            : data.checked > 0
              ? "最近检查 " +
                dateLabel(data.checked * 1000) +
                " · " +
                data.sites +
                " 个域名"
              : "等待首次检查"}{" "}
          · {issues.length} 项异常
        </span>
        <UiButton disabled={busy || disabled || data.running} onClick={scan}>
          立即检查
        </UiButton>
      </div>
      {issues.map(([key, message]) => {
        const [kind, name] = key.split("/");
        return (
          <p key={key} className="access-url">
            <strong>
              {labels[kind] || kind}　{name}
            </strong>
            　{message}
          </p>
        );
      })}
    </>
  );
}
