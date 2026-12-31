import React, {
  useContext,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import * as KD from "@kubed/design-components";
import { Tooltip } from "./Tooltip";
import { contentText, fieldContext } from "../ui/context";
import { menuIcon } from "../ui/menu-icons";
import { useControlId } from "../ui/identifiers";

export const eventDetail = (detail: any) => ({ detail });
const iconNames: Record<string, string> = {
  "add-plus": "add",
  "angle-left": "chevron-left",
  "angle-right": "chevron-right",
  "arrow-left": "previous",
  "arrow-right": "next",
  ellipsis: "more",
  gen: "star",
  "gen-ai": "star",
  "file-open": "file",
  profile: "user-profile",
  history: "history-duotone",
  notification: "bell",
  "status-info": "information",
  menu: "listview",
  "full-screen": "expand",
  search: "magnifier",
  "grid-view": "grid-list",
  "list-view": "listview",
  script: "terminal",
  share: "topology",
  "exit-full-screen": "close",
  settings: "computing-setting",
  "stop-circle": "stop",
  send: "next",
  microphone: "listener",
  "microphone-off": "bell-off-duotone",
  "view-full": "expand",
  "view-horizontal": "eye",
  "view-vertical": "eye",
  "status-positive": "success",
  "status-negative": "error",
  "status-warning": "exclamation",
  remove: "trash",
  edit: "pen",
  external: "link",
  treeview: "listview",
};
const icon = (name?: string) => (name ? iconNames[name] || name : undefined);
export function Icon(p: any) {
  return (
    <KD.Icon
      name={icon(p.name)}
      size={typeof p.size === "number" ? p.size : p.size === "big" ? 24 : 16}
      color={p.color}
      aria-hidden="true"
    />
  );
}
export function follow(
  e: React.MouseEvent,
  href: string,
  callback?: (e: any) => void,
) {
  if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0)
    return;
  callback?.({ detail: { href }, preventDefault: () => e.preventDefault() });
}
export function Button(p: any) {
  const type =
    p.variant === "primary"
      ? "control"
      : p.variant === "inline-link" ||
          p.variant === "link" ||
          p.variant === "icon"
        ? "flat"
        : "default";
  if (p.href)
    return (
      <a
        className={`button button-${type} button-size-normal dk-link-button`}
        href={p.href}
        aria-label={p.ariaLabel}
        onClick={(e) => {
          if (p.disabled) e.preventDefault();
          else {
            follow(e, p.href, p.onFollow);
            p.onClick?.(e);
          }
        }}
      >
        <>
          {p.iconName && <Icon name={p.iconName} />}
          {p.children}
        </>
      </a>
    );
  const renderButton = (triggerProps?: object) => (
    <KD.Button
      className={
        p.className ||
        (p.variant === "icon"
          ? "dk-icon-button"
          : p.variant === "inline-link"
            ? "dk-inline-button"
            : undefined)
      }
      disabled={p.disabled || p.loading}
      loading={p.loading}
      type={type}
      htmlType={p.formAction === "submit" ? "submit" : "button"}
      icon={icon(p.iconName)}
      iconType={p.iconType}
      iconSize={p.iconSize || 16}
      onClick={p.onClick}
      aria-label={p.ariaLabel}
      aria-expanded={p.ariaExpanded}
      aria-controls={p.ariaControls}
      {...p.nativeButtonAttributes}
      {...triggerProps}
    >
      {p.children}
    </KD.Button>
  );
  return p.tooltip ? (
    <Tooltip content={p.tooltip} renderTrigger={renderButton} />
  ) : (
    renderButton()
  );
}
export function Link(p: any) {
  return (
    <a
      className={["dk-link", p.className].filter(Boolean).join(" ")}
      href={p.href}
      onClick={(e) => {
        follow(e, p.href, p.onFollow);
        p.onClick?.(e);
      }}
      aria-label={p.ariaLabel}
      aria-current={p.ariaCurrent}
      target={p.external ? "_blank" : undefined}
      rel={p.external ? "noopener noreferrer" : undefined}
    >
      {p.children}
    </a>
  );
}
function useControlAttributes(p: any, prefix = "input") {
  const generated = useControlId(prefix);
  const field = useContext(fieldContext);
  const id = p.controlId || p.id || generated;
  return {
    id,
    name: p.name || p.nativeInputAttributes?.name || id,
    "aria-labelledby":
      p.ariaLabel || p.children
        ? undefined
        : field?.id
          ? field.id + "-label"
          : undefined,
    "aria-describedby":
      p.nativeInputAttributes?.["aria-describedby"] || field?.errorId,
    "aria-label": p.ariaLabel,
  };
}
function inputAttributes(
  p: any,
  attributes: ReturnType<typeof useControlAttributes>,
) {
  return {
    ...attributes,
    "aria-label": p.ariaLabel,
    "aria-invalid": p.invalid || undefined,
    disabled: p.disabled,
    readOnly: p.readOnly,
    placeholder: p.placeholder,
    value: p.value ?? "",
    autoFocus: p.autoFocus,
    autoComplete:
      typeof p.autoComplete === "string" ? p.autoComplete : undefined,
    onFocus: p.onFocus,
    onBlur: p.onBlur,
    onKeyUp: p.onKeyUp,
    onKeyDown: (e: React.KeyboardEvent) =>
      p.onKeyDown?.({
        detail: e,
        preventDefault: () => e.preventDefault(),
        stopPropagation: () => e.stopPropagation(),
      }),
    ...p.nativeInputAttributes,
  };
}
export function Input(p: any) {
  const attributes = useControlAttributes(p);
  return (
    <div className="dk-input">
      {p.prefix}
      <KD.Input
        {...inputAttributes(p, attributes)}
        type={p.type || "text"}
        onChange={(_: any, value: string) =>
          p.onChange?.(eventDetail({ value }))
        }
      />
      {p.suffix}
      {p.clearable && p.value && (
        <Button
          variant="icon"
          ariaLabel="清空"
          iconName="close"
          onClick={() => p.onChange?.(eventDetail({ value: "" }))}
        />
      )}
    </div>
  );
}
export function Textarea(p: any) {
  const attributes = useControlAttributes(p, "textarea");
  return (
    <KD.TextArea
      {...inputAttributes(p, attributes)}
      rows={p.rows || 3}
      onChange={(value: string) => p.onChange?.(eventDetail({ value }))}
    />
  );
}
export function Autosuggest(p: any) {
  const id = useRef("dk-versions-" + Math.random().toString(36).slice(2));
  return (
    <>
      <Input
        {...p}
        nativeInputAttributes={{ ...p.nativeInputAttributes, list: id.current }}
      />
      <datalist id={id.current}>
        {p.options?.map((o: any) => (
          <option key={o.value} value={o.value}>
            {o.label}
          </option>
        ))}
      </datalist>
    </>
  );
}
function SelectSearch({ query, onQuery, onSearch, onKeyDown }: any) {
  const id = useControlId("option-search");
  const latestSearch = useRef(onSearch);
  latestSearch.current = onSearch;
  useEffect(() => {
    if (!latestSearch.current) return;
    const timer = setTimeout(() => latestSearch.current?.(query), 300);
    return () => clearTimeout(timer);
  }, [query]);
  return (
    <div className="dk-select-search">
      <input
        className="input"
        id={id}
        name={id}
        autoFocus
        value={query}
        placeholder="输入名称或关键词搜索"
        aria-label="搜索选项"
        onChange={(event) => onQuery(event.target.value)}
        onKeyDown={onKeyDown}
      />
    </div>
  );
}
function SelectControl(p: any) {
  const attributes = useControlAttributes(p, "select");
  const multiple = !!p.multiple;
  const control = useRef<any>();
  const [query, setQuery] = useState("");
  const searchable = p.filteringType === "auto";
  const options: any[] = p.options || [];
  const lookup = (v: any) => options.find((o) => o.value === v);
  // Kube Design exposes its native input through inputRef, but does not forward
  // id or ARIA props from Select. Bind them at the adapter boundary.
  useLayoutEffect(() => {
    const input: HTMLInputElement | undefined =
      control.current?.inputRef?.current;
    if (!input) return;
    for (const [key, value] of Object.entries(attributes)) {
      if (value) input.setAttribute(key, String(value));
      else input.removeAttribute(key);
    }
  });
  return (
    <div
      id={attributes.id + "-container"}
      className="dk-select"
      aria-label={p.ariaLabel}
      aria-invalid={p.invalid || undefined}
      onClickCapture={() => {
        if (!control.current?.state.visible) setQuery("");
      }}
      onKeyDown={(event) => {
        if (event.key === "Escape" && control.current?.state.visible) {
          event.preventDefault();
          event.stopPropagation();
          control.current.handleOptionsClose();
        }
      }}
    >
      <KD.Select
        ref={control}
        name={attributes.name}
        value={
          multiple
            ? (p.selectedOptions || []).map((o: any) => o.value)
            : (p.selectedOption?.value ?? "")
        }
        options={
          options.length || !p.onSearchQuery
            ? options
            : [{ value: "__empty_options__", label: "", disabled: true }]
        }
        onFetch={p.hasMore && p.onFetchMore ? p.onFetchMore : undefined}
        pagination={{
          page: 1,
          limit: Math.max(1, options.length),
          total: Math.max(1, options.length) + (p.hasMore ? 1 : 0),
        }}
        disabled={p.disabled}
        searchable={false}
        dorpdownRender={
          searchable
            ? (children: React.ReactNode) => {
                const matches = React.Children.toArray(children).filter(
                  (child: any) =>
                    child.props.option?.value !== "__empty_options__" &&
                    String(child.props.option?.label ?? "")
                      .toLowerCase()
                      .includes(query.trim().toLowerCase()),
                );
                return (
                  <>
                    <SelectSearch
                      query={query}
                      onQuery={setQuery}
                      onSearch={p.onSearchQuery}
                      onKeyDown={(event: React.KeyboardEvent) => {
                        if (event.key === "Enter") {
                          event.preventDefault();
                          const enabled: any = matches.find(
                            (child: any) => !child.props.option?.disabled,
                          );
                          if (enabled)
                            control.current?.handleOptionClick(
                              enabled.props.option,
                            );
                        }
                      }}
                    />
                    {matches.length ? (
                      matches
                    ) : (
                      <div className="select-options-empty">
                        {query.trim() ? "没有匹配的选项" : "暂无可选项"}
                      </div>
                    )}
                  </>
                );
              }
            : undefined
        }
        multi={multiple}
        placeholder={p.placeholder}
        onChange={(value: any) =>
          p.onChange?.(
            eventDetail(
              multiple
                ? { selectedOptions: (value || []).map(lookup).filter(Boolean) }
                : {
                    selectedOption: lookup(value) || {
                      value: "__clear__",
                      label: "",
                    },
                  },
            ),
          )
        }
      />
    </div>
  );
}
export const Select = (p: any) => <SelectControl {...p} />;
export const Multiselect = (p: any) => <SelectControl {...p} multiple />;
export function Checkbox(p: any) {
  const attributes = useControlAttributes(p, "checkbox");
  return (
    <KD.Checkbox
      {...attributes}
      checked={p.checked}
      indeterminate={p.indeterminate}
      disabled={p.disabled}
      onChange={(checked: boolean) => p.onChange?.(eventDetail({ checked }))}
    >
      {p.children}
    </KD.Checkbox>
  );
}
export function RadioButton(p: any) {
  const attributes = useControlAttributes(p, "radio");
  return (
    <KD.Radio
      {...attributes}
      checked={p.checked}
      value={p.value}
      disabled={p.disabled}
      onChange={p.onSelect}
    >
      {p.children}
    </KD.Radio>
  );
}
export function Toggle(p: any) {
  const attributes = useControlAttributes(p, "switch");
  return (
    <span className="dk-toggle">
      <button
        {...attributes}
        type="button"
        role="switch"
        aria-checked={!!p.checked}
        className={
          "toggle" +
          (p.checked ? " checked" : "") +
          (p.disabled ? " disabled" : "")
        }
        disabled={p.disabled}
        onClick={() => p.onChange?.(eventDetail({ checked: !p.checked }))}
      />
      {p.children}
    </span>
  );
}
export function ButtonDropdown(p: any) {
  const items = (p.items || []).flatMap((item: any) => item.items || [item]);
  const panel = useRef<HTMLDivElement>(null);
  const menuID = useControlId("menu");
  const [expanded, setExpanded] = useState(false);
  const rowMenu =
    p.variant === "icon" && ["more", "ellipsis"].includes(p.iconName);
  const floating =
    rowMenu && typeof HTMLElement.prototype.showPopover === "function";
  const label = p.ariaLabel || p.text || "可用操作";
  useEffect(() => {
    const element = panel.current;
    if (!element) return;
    const sync = () => setExpanded(element.matches(":popover-open"));
    const close = (event: Event) => {
      if (
        event.type === "scroll" &&
        event.target instanceof Node &&
        element.contains(event.target)
      )
        return;
      if (element.matches(":popover-open")) element.hidePopover();
    };
    element.addEventListener("toggle", sync);
    window.addEventListener("scroll", close, true);
    window.addEventListener("resize", close);
    return () => {
      element.removeEventListener("toggle", sync);
      window.removeEventListener("scroll", close, true);
      window.removeEventListener("resize", close);
    };
  }, [floating]);
  const buttons = items.map((item: any) => (
    <Button
      key={item.id}
      disabled={item.disabled}
      variant="inline-link"
      iconName={item.iconName || menuIcon(item.id, item.text)}
      onClick={() => {
        if (panel.current?.matches(":popover-open"))
          panel.current.hidePopover();
        p.onItemClick?.(eventDetail({ id: item.id }));
      }}
    >
      {item.text}
    </Button>
  ));
  if (floating) {
    return (
      <span className="dk-dropdown-trigger">
        <Button
          disabled={p.disabled}
          ariaLabel={label}
          ariaExpanded={expanded}
          ariaControls={menuID}
          className="dk-icon-button dk-row-menu-trigger"
          variant="icon"
          iconName={p.iconName}
          onClick={(event: React.MouseEvent<HTMLButtonElement>) => {
            const element = panel.current;
            if (!element) return;
            if (element.matches(":popover-open")) {
              element.hidePopover();
              return;
            }
            const rect = event.currentTarget.getBoundingClientRect();
            element.showPopover();
            const { width, height } = element.getBoundingClientRect();
            const doc = document.documentElement;
            const left = Math.max(
              8,
              Math.min(rect.right - width, doc.clientWidth - width - 8),
            );
            const below = rect.bottom + 6;
            const top =
              below + height <= doc.clientHeight - 8
                ? below
                : Math.max(8, rect.top - height - 6);
            element.style.left = left + "px";
            element.style.top = top + "px";
            if (event.detail === 0)
              element
                .querySelector<HTMLButtonElement>("button:not(:disabled)")
                ?.focus();
          }}
        />
        <div
          ref={panel}
          id={menuID}
          {...{ popover: "auto" }}
          className="dk-menu dk-floating-row-menu"
          role="group"
          aria-label={label}
        >
          {buttons}
        </div>
      </span>
    );
  }
  return (
    <KD.Dropdown
      trigger="click"
      placement="bottomRight"
      disabled={p.disabled}
      content={
        <div className="dk-menu" role="group" aria-label={label}>
          {buttons}
        </div>
      }
    >
      <span className="dk-dropdown-trigger">
        <Button
          disabled={p.disabled}
          ariaLabel={p.ariaLabel}
          className={p.text ? "dk-top-menu-button" : undefined}
          iconName={
            p.triggerContent
              ? undefined
              : p.iconName || (p.children?.length ? "chevron-down" : "more")
          }
          variant={p.variant === "icon" || p.text ? "icon" : "normal"}
        >
          {p.triggerContent || p.text || p.children}
        </Button>
      </span>
    </KD.Dropdown>
  );
}
export { Popover } from "./Popover";
const tagTypes: Record<string, string> = {
  success: "primary",
  warning: "warning",
  error: "error",
  danger: "error",
  info: "info",
  pending: "secondary",
  loading: "info",
};
export function StatusIndicator(p: any) {
  const text = String(p.state || contentText(p.children)).trim();
  const waiting =
    /^(queued|pending|排队中|待执行|等待签发|等待中)/i.test(text) ||
    p.type === "pending";
  const active =
    waiting ||
    p.type === "in-progress" ||
    p.type === "loading" ||
    /^(running|starting|deploying|building|processing|运行中|执行中|启动中|部署中|构建中|签发中|同步中|处理中|重试中)/i.test(
      text,
    );
  return (
    <KD.Tag
      type={tagTypes[p.type] || "default"}
      className={
        active
          ? `dk-status-live${waiting ? " dk-status-waiting" : ""}`
          : undefined
      }
    >
      {p.children}
    </KD.Tag>
  );
}
export function Alert(p: any) {
  return (
    <div
      className={`dk-alert dk-alert-${p.type || "info"}`}
      role={p.type === "error" ? "alert" : "status"}
    >
      <KD.Alert
        type={p.type === "success" ? "info" : p.type || "info"}
        icon={p.type === "success" ? "success" : undefined}
        title={p.header ? <>{p.header}</> : undefined}
        message={<>{p.children}</>}
      />
      {p.dismissible && (
        <Button
          variant="icon"
          iconName="close"
          ariaLabel={p.dismissAriaLabel || "关闭提示"}
          onClick={p.onDismiss}
        />
      )}
    </div>
  );
}
export const Spinner = (p: any) => (
  <span role="status" aria-label={p.ariaLabel || "正在加载"}>
    <KD.Loading size={p.size === "large" ? 28 : 20} />
  </span>
);
export function ProgressBar(p: any) {
  return (
    <div
      className="dk-progress"
      role="progressbar"
      aria-label={p.label}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={p.value}
    >
      <KD.Progress
        percent={p.value}
        status={p.status === "error" ? "danger" : "primary"}
      />
      {p.additionalInfo && <span>{p.additionalInfo}</span>}
    </div>
  );
}
export function FileUpload(p: any) {
  const attributes = useControlAttributes(p, "upload");
  const input = useRef<HTMLInputElement>(null);
  return (
    <>
      <Button onClick={() => input.current?.click()} iconName="file">
        {p.i18nStrings?.uploadButtonText?.(false) || "选择文件"}
      </Button>
      <input
        {...attributes}
        ref={input}
        type="file"
        accept={p.accept}
        multiple={p.multiple}
        hidden
        onChange={(e) => {
          p.onChange?.(
            eventDetail({ value: Array.from(e.currentTarget.files || []) }),
          );
          e.currentTarget.value = "";
        }}
      />
      {p.children}
    </>
  );
}
