import { statusLabel } from "../display-labels";
import {
  forwardRef,
  useEffect,
  useImperativeHandle,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { observer } from "mobx-react-lite";
import { UiTooltip } from "../kube-design/controls";
import { createRowIdentity } from "./row-identity";
import { Table } from "../kube-design/catalog";
import { elements, valueAt } from "./context";
import { shallowCell } from "../state";
import { useControlId } from "./identifiers";

export const UiTableColumn = (_: any) => null;
const EMPTY: any[] = [];

export default observer(
  forwardRef<any, any>(function UiTable(p, ref) {
    const [selectionKeys] = useState(() => shallowCell(new Set<string>()));
    const [sort, setSort] = useState(p.defaultSort || {});
    const host = useRef<HTMLDivElement>(null);
    const [state] = useState(() => shallowCell(p));
    const [key] = useState(() => createRowIdentity(() => state.value.rowKey));
    const regionId = useControlId("table");
    const data = p.data || EMPTY;
    const columns = elements(p.children).filter(
      (child) => child.type === UiTableColumn,
    );
    const selected = data.filter((row: any) =>
      selectionKeys.value.has(key(row)),
    );
    function selection(rows: any[]) {
      selectionKeys.value = new Set(rows.map(key));
      state.value.onSelectionChange?.(rows);
    }
    useLayoutEffect(() => {
      state.value = p;
    }, [p, state]);
    useEffect(() => {
      if (selected.length !== selectionKeys.value.size) selection(selected);
    }, [data]);
    useImperativeHandle(
      ref,
      () => ({
        clearSelection: () => selection([]),
        toggleRowSelection: (row: any, on?: boolean) => {
          const keys = new Set(selectionKeys.value);
          const value = key(row);
          if (on ?? !keys.has(value)) keys.add(value);
          else keys.delete(value);
          selection(
            (state.value.data || EMPTY).filter((r: any) => keys.has(key(r))),
          );
        },
        getSelectionRows: () =>
          (state.value.data || EMPTY).filter((r: any) =>
            selectionKeys.value.has(key(r)),
          ),
      }),
      [],
    );

    const definitions = columns
      .filter((col) => col.props.type !== "selection")
      .map(({ props }, index) => {
        const rendered = new Map(
          data.map((row: any, i: number) => [
            row,
            typeof props.children === "function"
              ? props.children({
                  row,
                  $index: i,
                  column: { property: props.prop },
                })
              : (props.children ??
                (props.type === "index"
                  ? i + 1
                  : props.status
                    ? statusLabel(valueAt(row, props.prop || ""))
                    : String(valueAt(row, props.prop || "") ?? ""))),
          ]),
        );
        return {
          id: String(props.prop || index),
          header: props.label || "",
          width: props.width || props.minWidth,
          iconName: props.iconName,
          status: props.status,
          sortingField: props.sortable ? props.prop : undefined,
          cell: (row: any) => {
            const value = rendered.get(row);
            if (
              !props.showOverflowTooltip ||
              typeof value !== "string" ||
              !value
            )
              return value;
            return (
              <UiTooltip
                content={value}
                overflowOnly
                style={{
                  maxWidth: Number(props.width || props.minWidth) || undefined,
                }}
              >
                {value}
              </UiTooltip>
            );
          },
        };
      });
    return (
      <div
        ref={host}
        id={p.id || regionId}
        className={["ui-table", p.className].filter(Boolean).join(" ")}
        style={p.style}
      >
        <Table
          items={data}
          columnDefinitions={definitions}
          trackBy={key}
          selectionType={
            p.selectionType ||
            (columns.some(({ props }) => props.type === "selection")
              ? "multi"
              : undefined)
          }
          selectedItems={selected}
          isSelectionDisabled={p.isSelectionDisabled}
          batchToolbar={
            selected.length > 0 && p.batchActions
              ? p.batchActions(selected, () => selection([]))
              : undefined
          }
          onSelectionChange={({ detail }: any) =>
            selection(detail.selectedItems)
          }
          onRowClick={
            p.onRowClick
              ? ({ detail }: any) => p.onRowClick(detail.item)
              : undefined
          }
          sortingColumn={sort.prop ? { sortingField: sort.prop } : undefined}
          sortingDescending={sort.order === "descending"}
          onSortingChange={({ detail }: any) => {
            const prop = detail.sortingColumn.sortingField,
              order = detail.isDescending ? "descending" : "ascending";
            setSort({ prop, order });
            p.onSortChange?.({ prop, order, column: { property: prop } });
          }}
          variant={p.variant || "container"}
          wrapLines={p.wrapLines}
          loading={p.loading}
          stickyHeader={p.stickyHeader !== false}
          header={p.header}
          toolbarActions={p.toolbarActions}
          filter={p.filter}
          maxHeight={
            p.maxHeight &&
            (/^\d+$/.test(String(p.maxHeight))
              ? Number(p.maxHeight)
              : p.maxHeight)
          }
          pagination={p.pagination}
          preferences={p.preferences}
          footer={p.footer}
          empty={
            p.empty || (
              <div className="kube-empty">{p.emptyText || "暂无数据"}</div>
            )
          }
          ariaLabels={{
            tableLabel: p["aria-label"] || "资源列表",
            itemSelectionLabel: (_: any, row: any) =>
              "选择 " +
              (row.name || row.username || row.domain || row.id || "资源"),
          }}
        />
      </div>
    );
  }),
);
