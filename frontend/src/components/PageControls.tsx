import { observer } from "mobx-react-lite";
import { useController, derived, each } from "../state";
import { Design, C, UiSelect, UiOption } from "../kube-design/controls";
const defaults = {
  currentPage: 1,
  pageSize: 20,
  pageSizes: [20, 50, 100],
  total: 0,
  layout: "prev,pager,next",
};

type Props = {
  currentPage?: number;
  pageSize?: number;
  pageSizes?: number[];
  total?: number;
  hasNextPage?: boolean;
  layout?: string;
  disabled?: boolean;
} & Record<string, any>;
export default observer(function PageControls(incoming: Props) {
  return useController({ ...defaults, ...incoming }, null, (props, emit) => {
    const pages = derived(() =>
      Math.max(1, Math.ceil(props.total / props.pageSize)),
    );
    function page(value: number) {
      if (
        props.disabled ||
        value < 1 ||
        (props.hasNextPage === undefined
          ? value > pages.value
          : value > props.currentPage && !props.hasNextPage) ||
        value === props.currentPage
      )
        return;
      emit("update:currentPage", value);
      emit("current-change", value);
      emit("change", value, props.pageSize);
    }
    function size(value: number) {
      if (value === props.pageSize) return;
      emit("update:pageSize", value);
      emit("update:currentPage", 1);
      emit("size-change", value);
      emit("change", 1, value);
    }
    return () => (
      <>
        <div className={"ao-pagination-controls"}>
          {props.layout.includes("sizes") ? (
            <div className="ao-pagination-size">
              <span aria-hidden="true">每页显示</span>
              <UiSelect
                modelValue={props.pageSize}
                aria-label={"选择每页条数"}
                disabled={props.disabled}
                onChange={size}
              >
                {each(props.pageSizes, (n) => (
                  <UiOption value={n} label={String(n)} key={n} />
                ))}
              </UiSelect>
            </div>
          ) : null}
          {props.layout.includes("total") && (
            <span className="ao-pagination-total">总数 {props.total}</span>
          )}
          <Design
            component={C.Pagination}
            properties={{
              currentPageIndex: props.currentPage,
              pagesCount: pages.value,
              hasNextPage: props.hasNextPage,
              disabled: props.disabled,
              onChange: (e: any) => page(e.detail.currentPageIndex),
              ariaLabels: {
                nextPageLabel: "下一页",
                previousPageLabel: "上一页",
                pageLabel: (n: number) => "第 " + n + " 页",
              },
            }}
          />
        </div>
      </>
    );
  });
});
