import React, { useEffect, useRef, useState } from "react";
import { Audit } from "./Security";
import ResourceLandingHeader from "../src/components/ResourceLandingHeader";
import PageControls from "../src/components/PageControls";
import { C } from "../src/kube-design/controls";
import { Search } from "../src/kube-design/icons";
import {
  UiInput,
  UiTable,
  UiTableColumn,
  UiTag,
  UiSwitch,
  UiAlert,
} from "../src/ui";
import { api, dateLabel } from "./api";

const tabs = [
  { id: "logs", label: "服务运行日志", route: "logs" },
  { id: "requests", label: "请求日志", route: "requests" },
  { id: "audit", label: "管理员审计", route: "audit" },
];
export default function Logs({ view }) {
  return (
    <section className="ao-workspace console-page gateway-page">
      <ResourceLandingHeader
        view={view}
        tabs={tabs}
        title="日志"
        label="日志类型"
        iconName="log"
        description={
          view === "audit"
            ? "查看本机最近 2,000 条操作和安全提醒，记录在重启后保留。"
            : view === "requests"
              ? "本机保留最近 500 条站点请求，升级或重启后仍可查看。"
              : "查看本次启动以来最近 500 条服务运行日志。"
        }
      />
      {view === "audit" ? (
        <Audit />
      ) : (
        <LogTable key={view} requests={view === "requests"} />
      )}
    </section>
  );
}
function LogTable({ requests }) {
  const [entries, setEntries] = useState([]),
    [auto, setAuto] = useState(true),
    [query, setQuery] = useState(""),
    [page, setPage] = useState(1),
    [size, setSize] = useState(20),
    [error, setError] = useState("");
  const sequence = useRef(0),
    cursor = useRef("");
  async function load() {
    const id = ++sequence.current;
    try {
      const data = await api(
        "logs?kind=" + (requests ? "requests" : "service") + cursor.current,
      );
      if (id !== sequence.current) return;
      const fresh = data.entries;
      if (data.reset || fresh.length) {
        cursor.current =
          "&stream=" +
          encodeURIComponent(data.stream) +
          "&after=" +
          (fresh[0]?.id || 0);
        setEntries((old) =>
          data.reset ? fresh : [...fresh, ...old].slice(0, data.limit),
        );
      }
      setError("");
    } catch (e) {
      if (id === sequence.current) setError(e.message);
    }
  }
  useEffect(() => {
    load();
    return () => {
      sequence.current++;
    };
  }, []);
  useEffect(() => {
    if (!auto) return;
    const refresh = () => {
      if (!document.hidden) load();
    };
    const timer = setInterval(refresh, 5000);
    document.addEventListener("visibilitychange", refresh);
    return () => {
      clearInterval(timer);
      document.removeEventListener("visibilitychange", refresh);
    };
  }, [auto]);
  const results = entries.filter((row) =>
    Object.values(row)
      .join(" ")
      .toLowerCase()
      .includes(query.trim().toLowerCase()),
  );
  const current = Math.min(page, Math.max(1, Math.ceil(results.length / size)));
  return (
    <>
      {error && <UiAlert type="error" title={error} closable={false} />}
      <UiTable
        rowKey="id"
        className="ao-table local-logs"
        data={results.slice((current - 1) * size, current * size)}
        emptyText={
          query ? "没有匹配的日志" : requests ? "暂无站点请求" : "暂无服务日志"
        }
        filter={
          <UiInput
            prefixIcon={Search}
            clearable
            modelValue={query}
            onUpdateModelValue={(v) => {
              setQuery(v);
              setPage(1);
            }}
            placeholder={
              requests
                ? "搜索域名、路径、IP 或状态码…"
                : "搜索日志级别、模块或消息…"
            }
          />
        }
        toolbarActions={
          <>
            <span className="log-auto">
              每 5 秒刷新{" "}
              <UiSwitch
                modelValue={auto}
                aria-label="自动刷新"
                onUpdateModelValue={setAuto}
              />
            </span>
            <C.Button
              variant="icon"
              iconName="refresh"
              ariaLabel="刷新日志"
              tooltip="刷新日志"
              onClick={load}
            />
          </>
        }
        footer={
          <PageControls
            currentPage={current}
            onUpdateCurrentPage={setPage}
            pageSize={size}
            onUpdatePageSize={setSize}
            total={results.length}
            layout="sizes,total,prev,pager,next"
          />
        }
      >
        <UiTableColumn
          label="时间"
          width="175"
          children={({ row }) => dateLabel(row.time)}
        />
        {!requests && (
          <UiTableColumn
            label="级别"
            width="90"
            children={({ row }) => (
              <UiTag
                type={
                  row.level === "error"
                    ? "danger"
                    : row.level === "warn"
                      ? "warning"
                      : "info"
                }
              >
                {(row.level || "info").toUpperCase()}
              </UiTag>
            )}
          />
        )}
        {!requests && (
          <UiTableColumn
            label="模块"
            prop="logger"
            width="175"
            showOverflowTooltip
          />
        )}
        {!requests && (
          <UiTableColumn
            label="消息"
            children={({ row }) => (
              <span className="log-message">
                {row.message}
                {row.host ? " · " + row.host : ""}
              </span>
            )}
          />
        )}
        {requests && (
          <UiTableColumn
            label="来源 IP"
            prop="ip"
            width="155"
            showOverflowTooltip
          />
        )}
        {requests && (
          <UiTableColumn
            label="域名"
            prop="host"
            minWidth="195"
            showOverflowTooltip
          />
        )}
        {requests && <UiTableColumn label="方法" prop="method" width="80" />}
        {requests && (
          <UiTableColumn
            label="路径"
            prop="path"
            minWidth="225"
            showOverflowTooltip
          />
        )}
        {requests && (
          <UiTableColumn
            label="状态码"
            width="90"
            children={({ row }) => (
              <UiTag
                type={
                  row.status >= 500
                    ? "danger"
                    : row.status >= 400
                      ? "warning"
                      : "success"
                }
              >
                {row.status || "—"}
              </UiTag>
            )}
          />
        )}
        {requests && (
          <UiTableColumn
            label="耗时"
            width="110"
            children={({ row }) => (row.duration || 0).toFixed(2) + " ms"}
          />
        )}
      </UiTable>
    </>
  );
}
