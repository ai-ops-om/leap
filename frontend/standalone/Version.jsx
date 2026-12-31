import React, { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { UiAlert, UiButton, UiDialog, UiMessage } from "../src/ui";
import { api, notify } from "./api";
import "./version.css";

const phases = {
  queued: "已提交更新请求，等待更新服务响应…",
  downloading: "正在下载并校验发布文件，站点仍可访问。",
  restarting: "正在重启服务，完成后请重新登录。",
  failed: "更新失败，原程序未替换。请检查服务器网络后重试。",
  rolled_back: "新版本启动失败，已回滚到原版本。",
  recovery_failed: "回滚未完成，请检查服务器上的 leap-update.service 日志。",
  success: "更新成功",
};
const running = (phase) =>
  ["queued", "downloading", "restarting"].includes(phase);
const releaseURL = "https://github.com/ai-ops-om/leap/releases/";

export default function Version() {
  const [info, setInfo] = useState(null),
    [open, setOpen] = useState(false),
    [checking, setChecking] = useState(false),
    [sending, setSending] = useState(false),
    [problem, setProblem] = useState("");
  const seq = useRef(0),
    lock = useRef(false);
  const busy = sending || running(info?.phase);
  async function load(mode = "") {
    const request = ++seq.current;
    if (mode) setChecking(true);
    try {
      const result = await api("update" + (mode ? "?check=" + mode : ""));
      if (request !== seq.current) return;
      setProblem(result.message || "");
      setInfo(result);
      return result;
    } catch (e) {
      if (request === seq.current && e.status !== 401)
        setProblem("暂时无法连接服务，请稍后重试。");
    } finally {
      if (request === seq.current) setChecking(false);
    }
  }
  useEffect(() => {
    load().then((data) => {
      if (!data) return;
      if (!running(data.phase) && data.current !== "dev") load("auto");
    });
    return () => {
      seq.current++;
    };
  }, []);
  useEffect(() => {
    const refresh = () => {
      if (!document.hidden && !busy) load("auto");
    };
    const timer = setInterval(refresh, 6 * 60 * 60 * 1000);
    document.addEventListener("visibilitychange", refresh);
    return () => {
      clearInterval(timer);
      document.removeEventListener("visibilitychange", refresh);
    };
  }, [busy]);
  useEffect(() => {
    if (!busy || sending) return;
    const poll = setInterval(() => load(), 2500);
    return () => clearInterval(poll);
  }, [busy, sending]);
  useEffect(() => {
    if (!info || running(info.phase)) return;
    const target = sessionStorage.getItem("leap.updating");
    if (!target) return;
    sessionStorage.removeItem("leap.updating");
    if (info.current === target) UiMessage.success("已更新至 " + target);
    else if (info.target === target && phases[info.phase]) setOpen(true);
  }, [info]);
  const upgrade = async () => {
    if (lock.current || busy || checking) return;
    lock.current = true;
    setSending(true);
    try {
      const result = await api("update", "POST", { version: info.latest });
      sessionStorage.setItem("leap.updating", result.version);
      setInfo((prev) => ({ ...prev, phase: "queued", target: result.version }));
    } catch (e) {
      notify(e);
    } finally {
      lock.current = false;
      setSending(false);
    }
  };
  const available = info?.available && !problem;
  const current = info?.current === "dev" ? "开发版" : info?.current || "版本";
  const canUpdate = available && info.managed;
  const failed = ["failed", "rolled_back", "recovery_failed"].includes(
    info?.phase,
  );
  const show = () => {
    setOpen(true);
    if (!info?.latest && !checking && !busy) load("force");
  };
  return (
    <>
      <button
        type="button"
        className="leap-version"
        data-update={!!available || busy}
        onClick={show}
        aria-label={
          "版本 " +
          current +
          (busy
            ? "，正在更新"
            : available
              ? "，发现新版本 " + info.latest
              : "，检查更新")
        }
      >
        {current}
        {(available || busy) && (
          <span>
            {busy ? "更新中" : canUpdate ? "更新至 " + info.latest : "有新版本"}
          </span>
        )}
      </button>
      {open &&
        createPortal(
          <UiDialog
            modelValue={open}
            title="在线更新"
            headerIconName="refresh"
            className="ao-dialog"
            width={490}
            onClose={() => setOpen(false)}
            footer={
              <>
                <UiButton onClick={() => setOpen(false)}>关闭</UiButton>
                {!busy && (
                  <UiButton loading={checking} onClick={() => load("force")}>
                    检查更新
                  </UiButton>
                )}
                {(canUpdate || busy) && (
                  <UiButton
                    type="primary"
                    disabled={checking || busy}
                    loading={busy}
                    onClick={upgrade}
                  >
                    确认更新
                  </UiButton>
                )}
              </>
            }
          >
            <div className="version-info">
              <div>
                当前版本{" "}
                <strong>
                  {current} · {info?.platform}
                </strong>
              </div>
              <div>
                最新稳定版{" "}
                {info?.latest ? (
                  <a
                    className="console-link"
                    href={releaseURL + "tag/" + info.latest}
                    target="_blank"
                    rel="noreferrer"
                  >
                    {info.latest} · 查看更新说明
                  </a>
                ) : (
                  <span>{checking ? "正在检查…" : "—"}</span>
                )}
              </div>
              {problem && (
                <UiAlert type="warning" title={problem} closable={false} />
              )}
              {busy && (
                <UiAlert
                  type="info"
                  title={phases[info?.phase] || "正在提交更新…"}
                  closable={false}
                />
              )}
              {failed && (
                <UiAlert
                  type="warning"
                  title={phases[info.phase]}
                  closable={false}
                />
              )}
              {!busy && canUpdate && (
                <p>
                  将更新到 {info.latest}
                  ，保留本机配置和证书。重启会短暂中断站点访问，完成后需要重新登录。建议先到“服务器设置
                  → 备份与恢复”下载备份。
                </p>
              )}
              {!busy &&
                info?.latest &&
                !available &&
                !problem &&
                info.current !== "dev" && <p>当前已是最新版本。</p>}
              {!busy && info && !info.managed && (
                <p>
                  此实例未启用在线更新。Linux 服务器请运行新版
                  <a
                    href="https://github.com/ai-ops-om/leap#一键安装"
                    target="_blank"
                    rel="noreferrer"
                    className="console-link"
                  >
                    一键安装脚本
                  </a>
                  ，容器部署请重新构建并更新镜像。
                </p>
              )}
            </div>
          </UiDialog>,
          document.body,
        )}
    </>
  );
}
