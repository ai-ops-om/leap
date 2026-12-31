import React, { useState } from "react";
import { C } from "../src/kube-design/controls";
import { Search } from "../src/kube-design/icons";
import { UiAlert, UiInput, UiTable, UiTableColumn } from "../src/ui";
import PageControls from "../src/components/PageControls";
import { dateLabel, certDays } from "./api";
export default function Certificates({ model, metrics, load }) {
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
