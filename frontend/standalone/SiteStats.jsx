import React, { useEffect, useState } from "react";
import { C } from "../src/kube-design/controls";
import { Search } from "../src/kube-design/icons";
import {
  UiButton,
  UiCard,
  UiTable,
  UiTableColumn,
  UiInput,
  UiTag,
  UiAlert,
} from "../src/ui";
import PageControls from "../src/components/PageControls";
import { api, pendingSites } from "./api";
import "./stats.css";
import ServiceMetrics from "./ServiceMetrics";

const fmt = (n) => (n == null ? "—" : n.toLocaleString("zh-CN"));
const share = (n, total) =>
  !total || !n
    ? "0%"
    : n === total
      ? "100%"
      : n / total < 0.001
        ? "<0.1%"
        : n / total > 0.999
          ? ">99.9%"
          : Number(((100 * n) / total).toFixed(1)) + "%";
const palette = [
  "#168d79",
  "#4b78d8",
  "#e99a42",
  "#8666c8",
  "#50abc3",
  "#9baabc",
];
const states = [
  { label: "已启用", color: palette[0], tone: "success" },
  { label: "待同步", color: palette[2], tone: "warning" },
  { label: "解析失败", color: "#d25361", tone: "danger" },
  { label: "已停用", color: palette[5], tone: "info" },
];
const stateFor = (s) =>
  states[
    !s.enabled
      ? 3
      : s.dns_status === "ready"
        ? 0
        : s.dns_status === "error"
          ? 2
          : 1
  ];
const clock = (date) =>
  date.toLocaleTimeString("zh-CN", {
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
const total = (points, key) => points.reduce((sum, p) => sum + p[key], 0);
function summarize(model, traffic, hours) {
  const groups = new Map(model.groups.map((g) => [g.id, g.name]));
  const points = traffic
    ? Array.from({ length: hours }, (_, i) => ({
        time: new Date(Date.parse(traffic.start) + (24 - hours + i) * 3600000),
        visits: 0,
        reports: 0,
      }))
    : [];
  const rows = model.sites.map((site) => {
    const series = traffic?.sites[site.domain];
    let visits = 0,
      reports = 0;
    if (series)
      points.forEach((p, i) => {
        const j = i + 24 - hours;
        p.visits += series.visits[j];
        p.reports += series.reports[j];
        visits += series.visits[j];
        reports += series.reports[j];
      });
    const state = stateFor(site);
    return {
      domain: site.domain,
      group: groups.get(site.group_id) || "未分组",
      status: state.label,
      tone: state.tone,
      targets: site.targets?.length || 0,
      visits,
      reports,
    };
  });
  return {
    points,
    rows,
    visits: total(points, "visits"),
    reports: total(points, "reports"),
  };
}

function Switches({ options, value, change, label }) {
  return (
    <div className="stats-switch" role="group" aria-label={label}>
      {options.map(([id, name]) => (
        <button
          type="button"
          key={id}
          aria-pressed={id === value}
          onClick={() => change(id)}
        >
          {name}
        </button>
      ))}
    </div>
  );
}
const metricIcons = {
  "network-duotone": (
    <>
      <circle cx="12" cy="12" r="9" />
      <ellipse cx="12" cy="12" rx="4" ry="9" />
      <path d="M3 12h18" />
    </>
  ),
  "status-positive": (
    <>
      <circle cx="12" cy="12" r="9" />
      <path d="m8 12 3 3 5-6" />
    </>
  ),
  clock: (
    <>
      <circle cx="12" cy="12" r="9" />
      <path d="M12 7v5l3 2" />
    </>
  ),
  eye: (
    <>
      <path d="M2 12Q12 -3 22 12Q12 27 2 12Z" />
      <circle cx="12" cy="12" r="3" />
    </>
  ),
  "status-warning": <path d="M12 3 2 20h20ZM12 10v4m0 3v.1" />,
};
const seriesKeys = [
  ["visits", "访问次数", "#168d79"],
  ["reports", "失败上报", "#e28a36"],
];
function Trend({ points }) {
  const [hover, setHover] = useState(null);
  const n = points.length;
  const top = Math.max(1, ...points.flatMap((p) => [p.visits, p.reports]));
  const step = 10 ** Math.floor(Math.log10(top / 4));
  const max = 4 * Math.max(1, Math.ceil(top / 4 / step) * step);
  const x = (i) => (100 * i) / (n - 1),
    y = (v) => 100 - (100 * v) / max;
  const current = points[hover];
  const date = current?.time;
  return (
    <UiCard className="stats-chart">
      <header>
        <h2>访问趋势</h2>
        <div className="trend-legend">
          {seriesKeys.map(([key, label, color]) => (
            <span key={key}>
              <i style={{ background: color }} />
              {label}
            </span>
          ))}
        </div>
      </header>
      {!n ? (
        <div className="stats-empty">暂无统计数据</div>
      ) : (
        <div className="trend-frame">
          {[0, 1, 2, 3, 4].map((i) => (
            <div className="trend-grid" key={i} style={{ top: i * 25 + "%" }}>
              <span>{fmt((max * (4 - i)) / 4)}</span>
            </div>
          ))}
          <svg
            viewBox="0 0 100 100"
            preserveAspectRatio="none"
            aria-hidden="true"
          >
            <defs>
              <linearGradient id="visit-area" x1="0" y1="0" x2="0" y2="1">
                <stop stopColor="#18a58a" stopOpacity=".23" />
                <stop offset="1" stopColor="#18a58a" stopOpacity=".015" />
              </linearGradient>
            </defs>
            {seriesKeys.map(([key, , color]) => {
              const line = points
                .map((p, i) => x(i) + "," + y(p[key]))
                .join(" ");
              return (
                <g key={key}>
                  {key === "visits" && (
                    <polygon
                      points={"0,100 " + line + " 100,100"}
                      fill="url(#visit-area)"
                    />
                  )}
                  <polyline
                    points={line}
                    fill="none"
                    vectorEffect="non-scaling-stroke"
                    strokeWidth="2.4"
                    strokeLinejoin="round"
                    stroke={color}
                    strokeDasharray={key === "reports" ? "5 4" : undefined}
                  />
                </g>
              );
            })}
          </svg>
          <div className="trend-time">
            {Array.from({ length: 6 }, (_, i) => {
              const index = Math.round((i * (n - 1)) / 5);
              return (
                <span key={i} style={{ left: x(index) + "%" }}>
                  {clock(points[index].time)}
                </span>
              );
            })}
          </div>
          {!points.some((p) => p.visits || p.reports) && (
            <span className="trend-nodata">该时段暂无访问和上报</span>
          )}
          <div
            role="slider"
            tabIndex={0}
            aria-label="逐小时访问统计"
            aria-valuemin={1}
            aria-valuemax={n}
            aria-valuenow={current ? hover + 1 : n}
            aria-valuetext={
              clock((current || points[n - 1]).time) +
              "，访问 " +
              (current || points[n - 1]).visits +
              " 次，失败上报 " +
              (current || points[n - 1]).reports +
              " 次"
            }
            className="trend-hit"
            onPointerMove={(e) => {
              const b = e.currentTarget.getBoundingClientRect();
              setHover(
                Math.min(
                  n - 1,
                  Math.max(
                    0,
                    Math.round(((e.clientX - b.left) / b.width) * (n - 1)),
                  ),
                ),
              );
            }}
            onPointerDown={(e) => {
              const b = e.currentTarget.getBoundingClientRect();
              setHover(Math.round(((e.clientX - b.left) / b.width) * (n - 1)));
            }}
            onPointerLeave={() => setHover(null)}
            onFocus={() => setHover((i) => i ?? n - 1)}
            onBlur={() => setHover(null)}
            onKeyDown={(e) => {
              if (!["ArrowLeft", "ArrowRight", "Home", "End"].includes(e.key))
                return;
              e.preventDefault();
              setHover(
                e.key === "Home"
                  ? 0
                  : e.key === "End"
                    ? n - 1
                    : Math.max(
                        0,
                        Math.min(
                          n - 1,
                          (hover ?? n - 1) + (e.key === "ArrowLeft" ? -1 : 1),
                        ),
                      ),
              );
            }}
          >
            {current && (
              <div className="trend-line" style={{ left: x(hover) + "%" }}>
                {seriesKeys.map(([key, , color]) => (
                  <i
                    key={key}
                    style={{ top: y(current[key]) + "%", background: color }}
                  />
                ))}
                <div
                  className="trend-tip"
                  style={hover >= n / 2 ? { right: 9 } : { left: 9 }}
                >
                  <strong>
                    {date.getMonth() + 1} 月 {date.getDate()} 日 {clock(date)}
                  </strong>
                  {seriesKeys.map(([key, label, color]) => (
                    <div key={key}>
                      <i style={{ background: color }} />
                      {label}
                      <b>{fmt(current[key])}</b>
                    </div>
                  ))}
                </div>
              </div>
            )}
          </div>
        </div>
      )}
    </UiCard>
  );
}

function Distribution({ rows, visits }) {
  const [mode, setMode] = useState(null),
    [active, setActive] = useState(null);
  const byStatus = (mode ?? (visits ? "traffic" : "status")) === "status";
  const sorted = rows
    .filter((r) => r.visits)
    .sort((a, b) => b.visits - a.visits);
  const items = byStatus
    ? states.map((s) => ({
        ...s,
        count: rows.filter((r) => r.status === s.label).length,
      }))
    : sorted.slice(0, 5).map((r, i) => ({
        label: r.domain,
        count: r.visits,
        color: palette[i],
      }));
  if (!byStatus && sorted.length > 5)
    items.push({
      label: "其他站点",
      count: total(sorted.slice(5), "visits"),
      color: palette[5],
    });
  const sum = byStatus ? rows.length : visits;
  let offset = 0;
  const stops = items
    .filter((it) => it.count)
    .map((it) => {
      const start = offset;
      offset += (it.count / sum) * 100;
      return it.color + " " + start + "% " + offset + "%";
    });
  const highlight = items.find((s) => s.label === active);
  return (
    <UiCard className="stats-chart">
      <header>
        <h2>站点分布</h2>
        <Switches
          label="分布指标"
          options={[
            ["traffic", "访问占比"],
            ["status", "站点状态"],
          ]}
          value={byStatus ? "status" : "traffic"}
          change={(v) => {
            setActive(null);
            setMode(v);
          }}
        />
      </header>
      <div className="donut-body">
        <div
          className="stats-donut"
          style={
            sum ? { background: "conic-gradient(" + stops.join(",") + ")" } : {}
          }
        >
          <div>
            <strong>
              {highlight ? share(highlight.count, sum) : fmt(sum)}
            </strong>
            <span>
              {highlight
                ? fmt(highlight.count) + (byStatus ? " 个站点" : " 次访问")
                : byStatus
                  ? "站点总数"
                  : "访问次数"}
            </span>
          </div>
        </div>
        <ul className="donut-legend">
          {items.map((s) => (
            <li
              key={s.label}
              tabIndex={0}
              onFocus={() => setActive(s.label)}
              onBlur={() => setActive(null)}
              onMouseEnter={() => setActive(s.label)}
              onMouseLeave={() => setActive(null)}
            >
              <i style={{ background: s.color }} />
              <span title={s.label}>{s.label}</span>
              <b>{fmt(s.count)}</b>
              <small>{share(s.count, sum)}</small>
            </li>
          ))}
          {!items.length && <li>该时段暂无访问</li>}
        </ul>
      </div>
    </UiCard>
  );
}

function SiteTable({ rows, visits, hours, available }) {
  const [search, setSearch] = useState(""),
    [sort, setSort] = useState({ prop: "visits", order: "descending" }),
    [page, setPage] = useState(1),
    [size, setSize] = useState(10);
  const query = search.trim().toLowerCase();
  const filtered = rows
    .filter((r) => (r.domain + " " + r.group).toLowerCase().includes(query))
    .sort((a, b) => {
      const key = sort.prop === "share" ? "visits" : sort.prop;
      const cmp =
        typeof a[key] === "number"
          ? a[key] - b[key]
          : a[key].localeCompare(b[key], "zh-CN", { numeric: true });
      return (
        (sort.order === "descending" ? -1 : 1) * cmp ||
        a.domain.localeCompare(b.domain)
      );
    });
  const current = Math.min(
    page,
    Math.max(1, Math.ceil(filtered.length / size)),
  );
  return (
    <UiTable
      rowKey="domain"
      aria-label="站点统计"
      className="stats-table"
      defaultSort={sort}
      data={filtered.slice((current - 1) * size, current * size)}
      onSortChange={(v) => {
        setPage(1);
        setSort(v);
      }}
      emptyText={query ? "没有匹配的站点" : "暂无站点"}
      filter={
        <>
          <h2>站点统计</h2>
          <span>近 {hours} 小时</span>
        </>
      }
      toolbarActions={
        <UiInput
          prefixIcon={Search}
          clearable
          modelValue={search}
          onUpdateModelValue={(v) => {
            setSearch(v);
            setPage(1);
          }}
          placeholder="搜索域名或分组…"
        />
      }
      footer={
        <PageControls
          currentPage={current}
          onUpdateCurrentPage={setPage}
          pageSize={size}
          pageSizes={[10, 20, 50]}
          onUpdatePageSize={setSize}
          total={filtered.length}
          layout="sizes,total,prev,pager,next"
        />
      }
    >
      <UiTableColumn
        prop="domain"
        label="入口域名"
        sortable="custom"
        children={({ row }) => (
          <strong className="stats-domain">{row.domain}</strong>
        )}
      />
      <UiTableColumn prop="group" label="站点分组" sortable="custom" />
      <UiTableColumn
        prop="status"
        label="状态"
        sortable="custom"
        status
        children={({ row }) => <UiTag type={row.tone}>{row.status}</UiTag>}
      />
      <UiTableColumn prop="targets" label="目标数" sortable="custom" />
      <UiTableColumn
        prop="visits"
        label="访问次数"
        sortable="custom"
        children={({ row }) => (available ? fmt(row.visits) : "—")}
      />
      <UiTableColumn
        prop="share"
        label="访问占比"
        sortable="custom"
        children={({ row }) =>
          available ? (
            <div className="share-cell">
              <div>
                <i
                  style={{
                    width: (visits ? (row.visits / visits) * 100 : 0) + "%",
                  }}
                />
              </div>
              {share(row.visits, visits)}
            </div>
          ) : (
            "—"
          )
        }
      />
      <UiTableColumn
        prop="reports"
        label="失败上报"
        sortable="custom"
        children={({ row }) => (
          <span className={row.reports ? "report-count" : ""}>
            {available ? fmt(row.reports) : "—"}
          </span>
        )}
      />
    </UiTable>
  );
}

export default function SiteStats({ model, reload }) {
  const [traffic, setTraffic] = useState(null),
    [hours, setHours] = useState(24),
    [error, setError] = useState(false);
  useEffect(() => {
    let current = true;
    api("usage?overview=1")
      .then((data) => {
        if (current) {
          setTraffic(data);
          setError(false);
        }
      })
      .catch(() => {
        if (current) setError(true);
      });
    return () => {
      current = false;
    };
  }, [model]);
  const { points, rows, visits, reports } = summarize(model, traffic, hours);
  const ready = rows.filter((r) => r.status === "已启用").length;
  const pending = pendingSites(model).length;
  const metrics = [
    ["站点总数", rows.length, "network-duotone", "#4b78d8"],
    ["已启用", ready, "status-positive", "#168d79"],
    ["待同步解析", pending, "clock", "#c58825"],
    ["访问次数", traffic ? visits : null, "eye", "#596bc2"],
    ["失败上报", traffic ? reports : null, "status-warning", "#d25361"],
  ];
  return (
    <>
      <C.Header
        variant="h1"
        iconName="grid-view"
        description={model.http_only ? "本机 HTTP 预览" : "按需 HTTPS 已启用"}
        actions={
          <div className="stats-controls">
            <Switches
              label="统计时段"
              options={[
                [6, "近 6 小时"],
                [12, "近 12 小时"],
                [24, "近 24 小时"],
              ]}
              value={hours}
              change={setHours}
            />
            <UiButton onClick={reload}>刷新状态</UiButton>
          </div>
        }
      >
        总览
      </C.Header>
      <div className="local-stats">
        {metrics.map(([label, value, icon, color]) => (
          <UiCard key={label}>
            <div>
              <span>{label}</span>
              <strong>{fmt(value)}</strong>
            </div>
            <span className="metric-icon" style={{ color }}>
              <svg
                width="22"
                height="22"
                viewBox="0 0 24 24"
                aria-hidden="true"
                fill="none"
                stroke="currentColor"
                strokeWidth="1.8"
                strokeLinecap="round"
                strokeLinejoin="round"
              >
                {metricIcons[icon]}
              </svg>
            </span>
          </UiCard>
        ))}
      </div>
      {error && (
        <UiAlert
          type="warning"
          title={
            traffic
              ? "统计刷新失败，暂时显示上次数据。"
              : "未能读取访问统计，请点击刷新状态重试。"
          }
          closable={false}
        />
      )}
      <ServiceMetrics model={model} />
      <div className="stats-charts">
        <Trend key={hours} points={points} />
        <Distribution rows={rows} visits={visits} />
      </div>
      <SiteTable
        rows={rows}
        visits={visits}
        hours={hours}
        available={!!traffic}
      />
      <p className="stats-note">
        每 30
        秒刷新，按小时汇总（含当前小时）。访问次数按入口页请求统计，失败上报记录目标探测异常，访客仍可能通过其他目标跳转。
      </p>
    </>
  );
}
