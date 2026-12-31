import React, { useEffect, useState } from "react";
import { UiCard } from "../src/ui";
import { api } from "./api";

function uptime(seconds) {
  const days = Math.floor(seconds / 86400),
    h = Math.floor(seconds / 3600) % 24,
    m = Math.floor(seconds / 60) % 60;
  if (days) return days + " 天 " + h + " 小时 " + m + " 分钟";
  if (h) return h + " 小时 " + m + " 分钟";
  return (m ? m + " 分钟 " : "") + (seconds % 60) + " 秒";
}
function number(value) {
  if (value == null) return "—";
  if (value > 0 && value < 0.01) return "<0.01";
  return value.toLocaleString("zh-CN", { maximumFractionDigits: 2 });
}

// Keep missing latency samples as gaps; an idle gateway has no response time.
function Sparkline({ points, field, color }) {
  const values = points.map((p) => p[field]);
  const present = values.filter((v) => v != null);
  if (!present.length) return null;
  const min = Math.min(...present),
    max = Math.max(...present);
  const base = field === "resident_bytes" || field === "heap_bytes" ? min : 0;
  const y = (v) =>
    max === base
      ? max === 0
        ? 26
        : 16
      : 26 - ((v - base) / (max - base)) * 22;
  const x = (i) => 100 - ((values.length - 1 - i) * 100) / 59;
  const path = values
    .map((v, i) =>
      v == null ? "" : (values[i - 1] == null ? "M" : "L") + x(i) + " " + y(v),
    )
    .join(" ");
  return (
    <svg
      className="service-spark"
      viewBox="0 0 100 30"
      preserveAspectRatio="none"
      aria-hidden="true"
      style={{ color }}
    >
      <path
        d={path}
        vectorEffect="non-scaling-stroke"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.7"
        strokeLinejoin="round"
        strokeLinecap="round"
      />
      {values.map((v, i) =>
        v != null && values[i - 1] == null && values[i + 1] == null ? (
          <circle key={i} cx={x(i)} cy={y(v)} r="1.7" fill="currentColor" />
        ) : null,
      )}
    </svg>
  );
}

export default function ServiceMetrics({ model }) {
  const [data, setData] = useState(null),
    [stale, setStale] = useState(false);
  useEffect(() => {
    let stopped = false,
      running = false;
    async function fetchMetrics() {
      if (running || document.hidden) return;
      running = true;
      try {
        const snapshot = await api("service-metrics");
        if (!stopped) {
          setData(snapshot);
          setStale(false);
        }
      } catch {
        if (!stopped) setStale(true);
      } finally {
        running = false;
      }
    }
    fetchMetrics();
    const timer = setInterval(fetchMetrics, 5000);
    document.addEventListener("visibilitychange", fetchMetrics);
    return () => {
      stopped = true;
      clearInterval(timer);
      document.removeEventListener("visibilitychange", fetchMetrics);
    };
  }, [model]);
  const points = data?.points || [];
  const latest = points.at(-1);
  const heap = latest && !latest.resident_bytes;
  const fields = [
    [
      "CPU 使用率",
      "cpu_percent",
      "%",
      "#168d79",
      "进程 CPU 占用，单核满载为 100%",
    ],
    [
      heap ? "Go 堆内存" : "常驻内存",
      heap ? "heap_bytes" : "resident_bytes",
      "MiB",
      "#4b78d8",
      heap
        ? "系统未提供常驻内存，显示 Go 堆对象大小"
        : "leap 进程当前占用的物理内存（RSS）",
    ],
    ["协程数", "goroutines", "", "#8067c3", "leap 当前的 Go 协程数"],
    [
      "请求速率",
      "requests_per_second",
      "次/秒",
      "#168d79",
      "近 1 分钟网关每秒平均完成的请求数，不含健康检查",
    ],
    [
      "平均响应耗时",
      "mean_ms",
      "ms",
      "#d38628",
      "近 1 分钟网关平均处理时间，无请求时显示 —",
    ],
    [
      "5xx 错误",
      "errors_5xx",
      "次",
      "#d25361",
      "近 1 分钟网关返回 HTTP 500–599 的请求数",
    ],
  ];
  return (
    <UiCard className="service-panel">
      <header>
        <h2>服务运行</h2>
        {data && (
          <>
            <span
              title={
                "启动时间 " + new Date(data.started).toLocaleString("zh-CN")
              }
            >
              已运行 {uptime(data.uptime_seconds)}
            </span>
            <span>累计请求 {number(data.requests)} 次</span>
          </>
        )}
        <small className={stale ? "service-stale" : ""} role="status">
          {stale
            ? data
              ? "刷新失败，显示上次采样"
              : "暂时无法获取服务指标"
            : latest
              ? "每 5 秒刷新 · " +
                new Date(latest.at).toLocaleTimeString("zh-CN", {
                  hour12: false,
                })
              : "正在读取指标…"}
        </small>
      </header>
      <dl>
        {fields.map(([label, field, unit, color, hint]) => {
          const raw = latest?.[field];
          return (
            <div key={field} title={hint}>
              <dt>{label}</dt>
              <dd>
                <strong>
                  {number(raw != null && unit === "MiB" ? raw / 1048576 : raw)}
                  {unit && raw != null && <small>{unit}</small>}
                </strong>
                <Sparkline points={points} field={field} color={color} />
              </dd>
            </div>
          );
        })}
      </dl>
      <footer>
        折线显示最近 5 分钟的变化。请求速率、响应耗时和错误数按近 1 分钟统计。
      </footer>
    </UiCard>
  );
}
