import { useRef, useState } from "react";
import * as KD from "@kubed/design-components";
import {
  Button,
  Checkbox,
  Icon,
  RadioButton,
  Select,
  Spinner,
  eventDetail,
} from "./primitives";
import { Modal } from "./surfaces";

export function Table(p: any) {
  const name = useRef("dk-selection-" + Math.random().toString(36).slice(2));
  const items: any[] = p.items || [];
  const key = (item: any) =>
    String(
      typeof p.trackBy === "function"
        ? p.trackBy(item)
        : (item[p.trackBy || "id"] ?? items.indexOf(item)),
    );
  const selected: any[] = p.selectedItems || [];
  const keys = new Set(selected.map(key));
  const update = (rows: any[]) =>
    p.onSelectionChange?.(eventDetail({ selectedItems: rows }));
  const selectable = items.filter((item) => !p.isSelectionDisabled?.(item));
  const pageSelected = selectable.filter((item) => keys.has(key(item))).length;
  const columns = (p.columnDefinitions || []).map(
    (column: any, index: number) => {
      const sorting = p.sortingColumn?.sortingField === column.sortingField;
      const sortable = column.sortingField && p.onSortingChange;
      return {
        key: column.id || String(index),
        dataIndex: "row",
        width: column.width,
        title: sortable ? (
          <button
            type="button"
            className="dk-sort"
            onClick={() =>
              p.onSortingChange(
                eventDetail({
                  sortingColumn: column,
                  isDescending: sorting && !p.sortingDescending,
                }),
              )
            }
          >
            {column.header}
            <Icon
              name={sorting && !p.sortingDescending ? "caret-up" : "caret-down"}
            />
          </button>
        ) : (
          column.header
        ),
        render: (row: any) => (
          <div
            className={
              column.status
                ? "dk-table-cell dk-table-status-cell"
                : "dk-table-cell"
            }
            onClick={(e) => {
              if (
                !(e.target as HTMLElement).closest(
                  "a,button,input,label,select,textarea,[role=button]",
                )
              ) {
                p.onRowClick?.(eventDetail({ item: row }));
              }
            }}
          >
            {column.iconName ? (
              <div className="dk-table-resource">
                <Icon name={column.iconName} size={28} />
                <div>{column.cell(row)}</div>
              </div>
            ) : (
              column.cell(row)
            )}
          </div>
        ),
      };
    },
  );
  if (p.selectionType) {
    const multi = p.selectionType === "multi";
    columns.unshift({
      key: "selection",
      dataIndex: "row",
      width: 44,
      title: multi ? (
        <Checkbox
          disabled={!selectable.length}
          checked={selectable.length > 0 && pageSelected === selectable.length}
          indeterminate={pageSelected > 0 && pageSelected < selectable.length}
          ariaLabel={p.ariaLabels?.allItemsSelectionLabel?.() || "选择本页全部"}
          onChange={({ detail }: any) =>
            update(detail.checked ? selectable : [])
          }
        />
      ) : (
        <span className="dk-visually-hidden">选择</span>
      ),
      render: (row: any) => {
        const checked = keys.has(key(row));
        const label =
          p.ariaLabels?.itemSelectionLabel?.(
            { selectedItems: selected },
            row,
          ) || "选择资源";
        return multi ? (
          <Checkbox
            checked={checked}
            disabled={p.isSelectionDisabled?.(row)}
            ariaLabel={label}
            onChange={({ detail }: any) =>
              update(
                detail.checked
                  ? [...selected, row]
                  : selected.filter((item) => key(item) !== key(row)),
              )
            }
          />
        ) : (
          <RadioButton
            checked={checked}
            disabled={p.isSelectionDisabled?.(row)}
            name={name.current}
            value={key(row)}
            ariaLabel={label}
            onSelect={() => update([row])}
          />
        );
      },
    });
  }
  return (
    <section
      className={`dk-table dk-table-${p.variant || "default"}${p.wrapLines ? " dk-table-wrap" : ""}`}
      aria-label={p.ariaLabels?.tableLabel}
    >
      {p.header && <div className="dk-table-header">{p.header}</div>}
      {(p.batchToolbar || p.filter || p.toolbarActions || p.preferences) && (
        <div className="dk-table-toolbar" data-batch={!!p.batchToolbar}>
          <div
            className="dk-table-tools"
            aria-hidden={p.batchToolbar ? true : undefined}
            {...(p.batchToolbar ? { inert: "" } : {})}
          >
            {p.filter && <div className="dk-table-filter">{p.filter}</div>}
            <div className="dk-table-actions">
              {p.preferences}
              {p.toolbarActions}
            </div>
          </div>
          {p.batchToolbar && (
            <div className="dk-table-batch" aria-label="批量操作" role="group">
              {p.batchToolbar}
              <Button
                className="dk-table-clear-selection"
                variant="inline-link"
                onClick={() => update([])}
              >
                取消选择
              </Button>
            </div>
          )}
        </div>
      )}
      <div
        className="dk-table-scroll"
        data-sticky={p.maxHeight && p.stickyHeader !== false ? true : undefined}
        style={{ maxHeight: p.maxHeight }}
        aria-busy={p.loading || undefined}
      >
        <KD.Table
          columns={columns}
          dataSource={items.map((row) => ({ row, rowId: key(row) }))}
          rowKey="rowId"
          emptyText={
            p.loading ? (
              <Spinner ariaLabel={p.loadingText} />
            ) : (
              p.empty || "暂无数据"
            )
          }
        />
      </div>
      {(p.footer || p.pagination) && (
        <div className="dk-table-footer">
          {p.footer}
          {p.pagination && (
            <div className="dk-table-pagination">{p.pagination}</div>
          )}
        </div>
      )}
    </section>
  );
}
export function Pagination(p: any) {
  const page = p.currentPageIndex || 1;
  const pages = p.pagesCount || 1;
  const change = (currentPageIndex: number) =>
    p.onChange?.(eventDetail({ currentPageIndex }));
  return (
    <div
      className="dk-pagination"
      role="group"
      aria-label={p.ariaLabel || "分页"}
    >
      <Button
        variant="icon"
        iconName="previous"
        ariaLabel={p.ariaLabels?.previousPageLabel || "上一页"}
        disabled={p.disabled || page <= 1}
        onClick={() => change(page - 1)}
      />
      <span aria-live="polite">
        {p.hasNextPage === undefined
          ? page + " / " + pages
          : "第 " + page + " 页"}
      </span>
      <Button
        variant="icon"
        iconName="next"
        ariaLabel={p.ariaLabels?.nextPageLabel || "下一页"}
        disabled={p.disabled || !(p.hasNextPage ?? page < pages)}
        onClick={() => change(page + 1)}
      />
    </div>
  );
}
export function Tabs(p: any) {
  const tabs = p.tabs || [];
  const activeIndex = tabs.findIndex((tab: any) => tab.id === p.activeTabId);
  return (
    <KD.Tabs
      type={p.type}
      activeName={activeIndex >= 0 ? `item-${activeIndex}` : undefined}
      onChange={(name: string) => {
        const tab = tabs[Number(name.slice(5))];
        if (tab) p.onChange?.(eventDetail({ activeTabId: tab.id }));
      }}
    >
      {tabs.map((tab: any, index: number) => (
        <KD.Tabs.TabPanel
          key={tab.id}
          name={`item-${index}`}
          label={tab.label}
          disabled={tab.disabled}
        >
          {tab.content}
        </KD.Tabs.TabPanel>
      ))}
    </KD.Tabs>
  );
}
export function CollectionPreferences(p: any) {
  const [open, setOpen] = useState(false);
  const [draft, setDraft] = useState(p.preferences || {});
  const sizes = (p.pageSizePreference?.options || []).map((option: any) => ({
    ...option,
    value: String(option.value),
  }));
  return (
    <>
      <Button
        variant="icon"
        iconName="settings"
        ariaLabel={p.title || "列表设置"}
        onClick={() => {
          setDraft(p.preferences || {});
          setOpen(true);
        }}
      />
      <Modal
        visible={open}
        header={p.title || "列表设置"}
        size="small"
        onDismiss={() => setOpen(false)}
        footer={
          <div className="ui-dialog__footer">
            <Button onClick={() => setOpen(false)}>
              {p.cancelLabel || "取消"}
            </Button>
            <Button
              variant="primary"
              onClick={() => {
                p.onConfirm?.(eventDetail(draft));
                setOpen(false);
              }}
            >
              {p.confirmLabel || "确认"}
            </Button>
          </div>
        }
      >
        <div className="dk-preferences">
          {sizes.length > 0 && (
            <div>
              <span>{p.pageSizePreference.title || "每页条数"}</span>
              <Select
                options={sizes}
                selectedOption={{ value: String(draft.pageSize) }}
                ariaLabel="每页条数"
                onChange={({ detail }: any) =>
                  setDraft({
                    ...draft,
                    pageSize: Number(detail.selectedOption.value),
                  })
                }
              />
            </div>
          )}
          {p.wrapLinesPreference && (
            <Checkbox
              checked={draft.wrapLines}
              onChange={({ detail }: any) =>
                setDraft({ ...draft, wrapLines: detail.checked })
              }
            >
              {p.wrapLinesPreference.label || "换行显示"}
            </Checkbox>
          )}
        </div>
      </Modal>
    </>
  );
}
