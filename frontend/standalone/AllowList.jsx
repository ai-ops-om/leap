import React, { useState } from "react";
import { UiButton, UiAlert, UiMessage } from "../src/ui";
import { api, dateLabel } from "./api";
import { Field, Pick, Popup, useTask } from "./Forms";
import { useSecurityData } from "./Security";

export default function AllowList({ close, reload }) {
  const { data, error, load } = useSecurityData("admin-ips", 5000);
  const [ip, setIP] = useState(""),
    [duration, setDuration] = useState("0"),
    [busy, run] = useTask();
  const permanent = data?.permanent || [];
  const apply = (action, addr, minutes = 0) =>
    run(async () => {
      const { message } = await api("admin-ips", "POST", {
        domain: data.domain,
        action,
        ip: addr.trim(),
        minutes: Number(minutes),
      });
      if (action === "allow-ip") {
        setIP("");
        setDuration("0");
      }
      await load();
      await reload();
      UiMessage.success(message);
    });
  const row = (addr, expiry) => (
    <div className="setting-line" key={addr}>
      <div className="access-url">
        <strong>{addr}</strong> {addr === data.current ? " · 当前登录" : ""}
        <div className="setting-hint">
          {expiry ? dateLabel(expiry) + " 到期" : "永久有效"}
        </div>
      </div>
      <div className="ao-actions">
        {expiry && (
          <UiButton
            link
            disabled={busy}
            onClick={() => apply("allow-ip", addr)}
          >
            转为永久
          </UiButton>
        )}
        <UiButton
          link
          disabled={
            busy || addr === data.current || (!expiry && permanent.length === 1)
          }
          onClick={() => apply("remove-ip", addr)}
        >
          移除
        </UiButton>
      </div>
    </div>
  );
  return (
    <Popup title="管理白名单" width={630} close={close} busy={busy}>
      {error && <UiAlert type="error" title={error} closable={false} />}
      {data && (
        <>
          <div className="ao-grid">
            <Field
              id="whitelist-ip"
              label="允许访问的 IP"
              placeholder="单个 IPv4 或 IPv6"
              value={ip}
              change={setIP}
            />
            <Pick
              label="有效期"
              value={duration}
              change={setDuration}
              options={[
                ["0", "永久"],
                ["30", "30 分钟"],
                ["60", "1 小时"],
                ["1440", "24 小时"],
              ]}
            />
          </div>
          <div className="security-row">
            <p className="ao-muted">添加和移除立即生效，无需重新解析。</p>
            <UiButton
              id="grant-ip"
              type="primary"
              disabled={busy || !ip.trim()}
              onClick={() => apply("allow-ip", ip, duration)}
            >
              添加 IP
            </UiButton>
          </div>
          {permanent.map((address) => row(address))}
          {Object.entries(data.temporary || {}).map(([address, expiry]) =>
            row(address, expiry),
          )}
          <p className="ao-muted">
            无法从页面移除当前登录 IP 或最后一个永久 IP。换网后可在直连 SSH
            终端执行 <code>sudo leap allow-ip</code> 自动放行当前公网 IP。
          </p>
        </>
      )}
    </Popup>
  );
}
