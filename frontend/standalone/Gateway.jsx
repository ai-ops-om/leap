import React, { useEffect, useState, useRef } from "react";
import ResourceLandingHeader from "../src/components/ResourceLandingHeader";
import ResourceCategories from "../src/components/ResourceCategories";
import PageControls from "../src/components/PageControls";
import { C } from "../src/kube-design/controls";
import { Search } from "../src/kube-design/icons";
import {
  UiAlert,
  UiButton,
  UiInput,
  UiMessage,
  UiTag,
  UiTable,
  UiTableColumn,
  UiRowActions,
  UiDropdownItem,
  UiTooltip,
  UiPopover,
} from "../src/ui";
import {
  api,
  address,
  notify,
  pendingSites,
  confirmAction,
  dateLabel,
  certDays,
  statusLabel,
} from "./api";
import { Pick, Field, Popup, useTask } from "./Management";
import SiteEditor from "./SiteEditor";

const sections = [
  { id: "sites", label: "站点", route: "sites" },
  { id: "certificates", label: "证书", route: "certificates" },
];
const urls = (values) => (
  <ol className="local-instructions">
    {values.map((url, i) => (
      <li key={i}>{url}</li>
    ))}
  </ol>
);
export default function Gateway(props) {
  const { view, model, reload, go } = props;
  const [metrics, setMetrics] = useState({
    usage: {},
    certificates: {},
  });
  const generation = useRef(0);
  async function load() {
    const id = ++generation.current;
    try {
      const result = await api("usage");
      if (id === generation.current) setMetrics(result);
    } catch (e) {
      notify(e);
    }
  }
  useEffect(() => {
    load();
    // Site metrics reload together with the 30-second state refresh.
    const refresh = () => {
      if (!document.hidden) load();
    };
    if (view === "certificates")
      document.addEventListener("visibilitychange", refresh);
    const timer = view === "certificates" ? setInterval(refresh, 5000) : null;
    return () => {
      generation.current++;
      clearInterval(timer);
      document.removeEventListener("visibilitychange", refresh);
    };
  }, [view, model]);
  return (
    <section className="ao-workspace console-page gateway-page">
      <ResourceLandingHeader
        view={view}
        tabs={sections}
        label="站点跳转"
        title={view === "sites" ? "站点管理" : "证书列表"}
        description={
          view === "sites"
            ? "管理域名、跳转目标与站点分组。"
            : "首次 HTTPS 访问时由 Caddy 自动验证域名并申请证书，到期前自动续期。"
        }
        iconName={view === "sites" ? "network-duotone" : "shield"}
      />
      {view === "sites" ? (
        <Sites model={model} metrics={metrics} reload={reload} go={go} />
      ) : (
        <Certificates model={model} metrics={metrics} load={load} />
      )}
    </section>
  );
}
function Sites({ model, metrics, reload, go }) {
  const [group, setGroup] = useState(""),
    [query, setQuery] = useState(""),
    [sort, setSort] = useState({ prop: "domain", order: "ascending" }),
    [page, setPage] = useState(1),
    [size, setSize] = useState(20),
    [popup, setPopup] = useState(null),
    [name, setName] = useState(""),
    [move, setMove] = useState(""),
    [busy, run] = useTask(),
    [progress, setProgress] = useState("");
  const table = useRef(null),
    selected = useRef([]);
  const pending = pendingSites(model),
    active = model.groups.find((g) => g.id === group);
  const groups = [
    { id: "", name: "全部" },
    ...model.groups,
    { id: "ungrouped", name: "未分组" },
  ].map((g) => ({
    ...g,
    count: model.sites.filter(
      (s) => !g.id || (s.group_id || "ungrouped") === g.id,
    ).length,
  }));
  const getUsage = (s) => metrics.usage[s.domain] || {};
  const value = (s) =>
    ({
      domain: s.domain,
      targets: s.targets.join(" "),
      certificate: certDays(metrics.certificates[s.domain]) ?? -99999,
      access: getUsage(s).visits || 0,
      report: getUsage(s).reports || 0,
      configuration: statusLabel(s),
    })[sort.prop];
  const filtered = model.sites
    .filter(
      (s) =>
        (!group || (s.group_id || "ungrouped") === group) &&
        [
          s.domain,
          ...s.targets,
          ...(s.fallback?.urls || []),
          s.fallback?.source,
        ]
          .join(" ")
          .toLowerCase()
          .includes(query.trim().toLowerCase()),
    )
    .sort((a, b) => {
      const x = value(a),
        y = value(b);
      return (
        (typeof x === "number"
          ? x - y
          : x.localeCompare(y, "zh-CN", { numeric: true })) *
        (sort.order === "descending" ? -1 : 1)
      );
    });
  const current = Math.min(
      page,
      Math.max(1, Math.ceil(filtered.length / size)),
    ),
    rows = filtered.slice((current - 1) * size, current * size);
  function reset() {
    table.current?.clearSelection();
    setPage(1);
  }
  function edit(old) {
    if (!model.accounts.length) {
      go("accounts");
      UiMessage.info("请先添加 DNS 账号");
      return;
    }
    if (!old && !address(model.settings)) {
      go("settings");
      UiMessage.info("请先确认服务器公网 IP");
      return;
    }
    setPopup({ type: "site", old });
  }
  async function done(failures) {
    await reload();
    reset();
    setQuery("");
    setGroup("");
    setPopup(
      failures.length
        ? { type: "message", title: "以下站点需要处理", body: urls(failures) }
        : null,
    );
    if (!failures.length) UiMessage.success("站点已保存");
  }
  function setGroupDialog(g) {
    setName(g?.name || "");
    setPopup({ type: "group", group: g });
  }
  function groupAction(action, g) {
    run(async () => {
      if (action === "delete")
        await confirmAction(
          "分组中的站点会移到未分组。",
          "删除分组“" + g.name + "”？",
          "删除",
        );
      await api("groups", "POST", { action, id: g?.id || "", name });
      await reload();
      setPopup(null);
      if (action === "delete") setGroup("");
      reset();
    });
  }
  function batch(action, items, group_id = "") {
    run(async () => {
      const ids = items.map((s) => s.id);
      let confirmed;
      if (action === "delete") {
        confirmed = await api("batch", "POST", {
          action: "preview-delete",
          ids,
        });
        const details = items.map(
          (s) =>
            s.domain +
            "　" +
            ((s.managed || confirmed[s.id] || [])
              .map((r) => r.type + " " + r.value)
              .join(" / ") || "无已同步记录"),
        );
        await confirmAction(
          "同时删除下列已同步的 DNS 记录，其他记录保留。\n" +
            details.join("\n"),
          "删除 " + items.length + " 个站点？",
          "确认删除",
        );
      }
      await api("batch", "POST", { action, ids, group_id, confirmed });
      await reload();
      setPopup(null);
      table.current?.clearSelection();
      UiMessage.success(
        {
          move: "已移动站点",
          delete: "站点及已同步的解析已删除",
        }[action],
      );
    });
  }
  function sync(items) {
    run(async () => {
      if (!address(model.settings)) {
        go("settings");
        return;
      }
      await confirmAction(
        "以下入口将指向 " +
          address(model.settings) +
          "\n" +
          items.map((s) => s.domain).join("\n"),
        "确认更新域名解析",
        "同步解析",
      );
      const failures = [];
      try {
        for (const [i, s] of items.entries()) {
          setProgress(`正在同步 ${i + 1} / ${items.length}　${s.domain}`);
          try {
            const result = await api("sites/" + s.id + "/sync", "POST");
            if (result.dns_status !== "ready")
              failures.push(s.domain + "　" + result.message);
          } catch (e) {
            failures.push(s.domain + "　" + e.message);
            if (e.status === 401) break;
          }
        }
        await reload();
        if (failures.length)
          setPopup({
            type: "message",
            title: "部分解析未完成",
            body: urls(failures),
          });
        else UiMessage.success("解析已更新，请等待公网生效");
      } finally {
        setProgress("");
      }
    });
  }
  function check(s) {
    run(async () => {
      const r = await api("sites/" + s.id + "/check", "POST");
      setPopup({
        type: "message",
        title: r.matches ? "已解析到本机" : "尚未确认解析",
        body: (
          <>
            <p>{r.addresses.join("、") || "未查到 IP"}</p>
            <p>{r.message}</p>
          </>
        ),
      });
    });
  }
  function reports(s) {
    run(async () => {
      const v = (await api("usage?domain=" + encodeURIComponent(s.domain)))
        .usage[s.domain];
      setPopup({
        type: "message",
        title: s.domain + " · 近 24 小时",
        body: (
          <>
            <p>
              访问 {v.visits} 次，收到失败上报 {v.reports} 次。
            </p>
            {v.recent?.length ? (
              v.recent.map((f, i) => (
                <div key={i}>
                  <strong>
                    {dateLabel(f.at)}　{f.ip}
                  </strong>
                  {urls(f.urls)}
                </div>
              ))
            ) : (
              <p>暂无最近上报记录</p>
            )}
          </>
        ),
      });
    });
  }
  const close = () => setPopup(null);
  return (
    <section className="console-inner ao-workspace">
      <ResourceCategories
        label="站点分组"
        icon="folder"
        value={group}
        items={groups}
        onChange={(v) => {
          setGroup(v);
          reset();
        }}
        itemProps={(g) => ({
          onDragOver: (e) => {
            if (g.id) e.preventDefault();
          },
          onDrop: (e) => {
            e.preventDefault();
            const id = e.dataTransfer.getData("text/plain"),
              site = model.sites.find((s) => s.id === id);
            if (g.id && site)
              batch(
                "move",
                selected.current.some((s) => s.id === id)
                  ? selected.current
                  : [site],
                g.id === "ungrouped" ? "" : g.id,
              );
          },
        })}
        actions={
          <>
            {active && (
              <C.ButtonDropdown
                ariaLabel="分组操作"
                iconName="more"
                variant="icon"
                items={[
                  { id: "edit", text: "编辑名称", iconName: "pen" },
                  { id: "delete", text: "删除分组", iconName: "trash" },
                ]}
                onItemClick={({ detail }) =>
                  detail.id === "edit"
                    ? setGroupDialog(active)
                    : groupAction("delete", active)
                }
              />
            )}
            <UiButton id="add-group" onClick={() => setGroupDialog()}>
              添加分组
            </UiButton>
          </>
        }
      />
      {pending.length > 0 && (
        <UiAlert
          title={progress || `${pending.length} 个站点等待同步解析`}
          closable={false}
        >
          <UiButton disabled={busy} onClick={() => sync(pending)}>
            {address(model.settings)
              ? "一键更新所有待处理解析"
              : "先确认服务器 IP"}
          </UiButton>
        </UiAlert>
      )}
      <UiTable
        ref={table}
        data={rows}
        rowKey="id"
        className="ao-table sites-table"
        height="100%"
        defaultSort={sort}
        onSelectionChange={(items) => (selected.current = items)}
        onSortChange={(v) => {
          setSort(v);
          reset();
        }}
        emptyText="暂无站点"
        filter={
          <UiInput
            modelValue={query}
            onUpdateModelValue={(v) => {
              setQuery(v);
              reset();
            }}
            clearable
            placeholder="搜索域名或跳转目标…"
            prefixIcon={Search}
          />
        }
        toolbarActions={
          <>
            <C.Button
              variant="icon"
              iconName="refresh"
              ariaLabel="刷新列表"
              tooltip="刷新列表"
              onClick={() => run(reload)}
            />
            <UiButton type="primary" id="new-site" onClick={() => edit()}>
              新建站点
            </UiButton>
          </>
        }
        batchActions={(items) => (
          <>
            <C.Button
              disabled={busy}
              className="dk-table-batch-danger"
              onClick={() => batch("delete", items)}
            >
              删除
            </C.Button>
            <C.Button
              disabled={busy}
              onClick={() => {
                setMove("");
                setPopup({ type: "move", items });
              }}
            >
              移动分组
            </C.Button>
          </>
        )}
        footer={
          <PageControls
            currentPage={current}
            onUpdateCurrentPage={setPage}
            pageSize={size}
            onUpdatePageSize={setSize}
            total={filtered.length}
            layout="sizes,total,prev,pager,next"
          />
        }
      >
        <UiTableColumn type="selection" width="48" />
        <UiTableColumn
          prop="domain"
          label="域名"
          minWidth="220"
          sortable="custom"
          children={({ row: s }) => (
            <div className="site-entry-links">
              <a
                className="console-link"
                draggable
                title="可拖动到分组"
                onDragStart={(e) => e.dataTransfer.setData("text/plain", s.id)}
                href={(model.http_only ? "http://" : "https://") + s.domain}
                target="_blank"
                rel="noreferrer"
              >
                {s.domain}
              </a>
            </div>
          )}
        />
        <UiTableColumn
          prop="targets"
          label="跳转目标"
          minWidth="260"
          sortable="custom"
          children={({ row: s }) => (
            <div className="site-targets">
              <UiTooltip
                overflowOnly
                content={s.targets[0]}
                className="console-target"
              >
                {s.targets[0] || "—"}
              </UiTooltip>
              {s.targets.length > 1 && (
                <UiPopover
                  trigger="hover"
                  width={420}
                  reference={
                    <UiTag className="console-count">
                      +{s.targets.length - 1}
                    </UiTag>
                  }
                >
                  {urls(s.targets)}
                </UiPopover>
              )}
            </div>
          )}
        />
        <UiTableColumn
          prop="certificate"
          label="证书"
          minWidth="110"
          sortable="custom"
          children={({ row: s }) => {
            if (model.http_only) return "仅 HTTP";
            const days = certDays(metrics.certificates[s.domain]);
            if (days != null) return days > 0 ? days + " 天" : "已过期";
            if (!s.enabled) return "已停用";
            if (s.dns_status !== "ready") return "待解析";
            return (
              <UiTooltip content="首次 HTTPS 访问时自动验证域名并申请证书">
                按需签发
              </UiTooltip>
            );
          }}
        />
        <UiTableColumn
          prop="access"
          label="访问次数"
          minWidth="110"
          sortable="custom"
          children={({ row: s }) => (
            <span title="近 24 小时，按小时汇总">
              {getUsage(s).visits ?? 0}
            </span>
          )}
        />
        <UiTableColumn
          prop="report"
          label="失败上报"
          minWidth="110"
          sortable="custom"
          children={({ row: s }) => (
            <UiButton link onClick={() => reports(s)}>
              {getUsage(s).reports ?? 0}
            </UiButton>
          )}
        />
        <UiTableColumn
          prop="configuration"
          label="配置状态"
          status
          minWidth="120"
          sortable="custom"
          children={({ row: s }) => (
            <UiTooltip content={s.message}>
              <UiTag
                type={
                  s.dns_status === "error"
                    ? "danger"
                    : s.enabled && s.dns_status === "ready" && s.targets.length
                      ? "success"
                      : "info"
                }
              >
                {statusLabel(s)}
              </UiTag>
            </UiTooltip>
          )}
        />
        <UiTableColumn
          label="操作"
          width="76"
          children={({ row: s }) => (
            <UiRowActions
              label={s.domain + " 操作"}
              onCommand={(v) =>
                ({
                  edit: () => edit(s),
                  sync: () => sync([s]),
                  check: () => check(s),
                  delete: () => batch("delete", [s]),
                })[v]()
              }
            >
              <UiDropdownItem command="edit">编辑</UiDropdownItem>
              <UiDropdownItem command="check">检查解析</UiDropdownItem>
              <UiDropdownItem command="sync" disabled={!s.enabled || busy}>
                重新同步解析
              </UiDropdownItem>
              <UiDropdownItem command="delete" disabled={busy}>
                删除
              </UiDropdownItem>
            </UiRowActions>
          )}
        />
      </UiTable>
      {popup?.type === "site" && (
        <SiteEditor
          model={model}
          old={popup.old}
          group={group}
          close={close}
          done={done}
        />
      )}
      {popup?.type === "message" && (
        <Popup title={popup.title} close={close}>
          {popup.body}
        </Popup>
      )}
      {popup?.type === "group" && (
        <Popup
          title={popup.group ? "编辑分组" : "添加分组"}
          close={close}
          busy={busy}
          submit={() => groupAction("save", popup.group)}
        >
          <Field
            label="分组名称"
            id="group-name"
            value={name}
            change={setName}
            maxLength={50}
          />
        </Popup>
      )}
      {popup?.type === "move" && (
        <Popup
          title="移动分组"
          close={close}
          busy={busy}
          submit={() => batch("move", popup.items, move)}
        >
          <Pick
            label="站点分组"
            value={move}
            change={setMove}
            options={[
              ["", "未分组"],
              ...model.groups.map((g) => [g.id, g.name]),
            ]}
          />
        </Popup>
      )}
    </section>
  );
}

function Certificates({ model, metrics, load }) {
  const [q, setQ] = useState(""),
    [page, setPage] = useState(1),
    [size, setSize] = useState(20);
  const stored = Object.entries(metrics.certificates).map(([domain, c]) => ({
    domain,
    ...c,
    days: certDays(c),
  }));
  const data = stored.filter((s) => s.domain.includes(q.trim().toLowerCase()));
  const current = Math.min(page, Math.max(1, Math.ceil(data.length / size)));
  return (
    <>
      {model.http_only && (
        <UiAlert
          title="当前为本机 HTTP 预览。正式部署后，首次 HTTPS 访问时会按需申请证书。"
          closable={false}
        />
      )}
      <UiTable
        data={data.slice((current - 1) * size, current * size)}
        rowKey="domain"
        className="ao-table"
        emptyText="暂无证书，首次 HTTPS 访问后自动签发"
        filter={
          <UiInput
            modelValue={q}
            onUpdateModelValue={(v) => {
              setQ(v);
              setPage(1);
            }}
            placeholder="搜索证书域名…"
            prefixIcon={Search}
            clearable
          />
        }
        toolbarActions={
          <C.Button
            variant="icon"
            iconName="refresh"
            ariaLabel="刷新列表"
            onClick={load}
          />
        }
        footer={
          <PageControls
            currentPage={current}
            onUpdateCurrentPage={setPage}
            pageSize={size}
            onUpdatePageSize={setSize}
            total={data.length}
            layout="sizes,total,prev,pager,next"
          />
        }
      >
        <UiTableColumn label="证书域名" prop="domain" />
        <UiTableColumn
          label="生效时间"
          children={({ row }) => dateLabel(row.from)}
        />
        <UiTableColumn
          label="到期时间"
          children={({ row }) => dateLabel(row.expires)}
        />
        <UiTableColumn
          label="剩余有效期"
          children={({ row }) => (row.days > 0 ? row.days + " 天" : "已过期")}
        />
        <UiTableColumn label="签发机构" prop="issuer" />
        <UiTableColumn
          label="状态"
          children={({ row }) =>
            row.status ||
            (row.days <= 0 ? "已过期" : row.days <= 30 ? "即将到期" : "有效")
          }
        />
      </UiTable>
    </>
  );
}
