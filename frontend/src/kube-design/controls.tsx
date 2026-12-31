import React, { forwardRef, useContext, useEffect, useState } from "react";
import { observer } from "mobx-react-lite";
import { Design } from "./Design";
import * as C from "./catalog";
import {
  checkboxContext,
  contentText,
  elements,
  fieldContext,
  formContext,
  radioContext,
} from "../ui/context";
import { useControlId } from "../ui/identifiers";

const status = (value: string) =>
  ({
    success: "success",
    danger: "error",
    error: "error",
    warning: "warning",
    info: "info",
    primary: "info",
  })[value as "success"] || "stopped";
const iconName = (component: any) => component?.designIconName;
const classes = (base: string, extra?: string) =>
  extra ? base + " " + extra : base;

export const UiOption = (_: any) => null;
export const UiTabPane = (_: any) => null;
export const UiDropdownItem = (_: any) => null;
export const UiDropdownMenu = (_: any) => null;
export const UiDescriptionsItem = (_: any) => null;

export function UiButton(p: any) {
  return (
    <span
      className={classes("ui-button", p.className)}
      onPointerDown={p.onPointerDown}
      style={p.style}
    >
      <C.Button
        variant={
          p.text || p.link
            ? "inline-link"
            : p.type === "primary" || p.variant === "primary"
              ? "primary"
              : "normal"
        }
        disabled={p.disabled}
        loading={p.loading}
        formAction={p.nativeType === "submit" ? "submit" : "none"}
        ariaLabel={p["aria-label"]}
        iconName={p.iconName || iconName(p.icon)}
        nativeButtonAttributes={{ id: p.id, form: p.form }}
        onClick={p.onClick}
      >
        {p.children}
      </C.Button>
    </span>
  );
}
export const UiInput = forwardRef<any, any>(function UiInput(p, ref) {
  const form = useContext(formContext),
    field = useContext(fieldContext);
  const [reveal, setReveal] = useState(false);
  const emit = (value: string) => {
    p.onUpdateModelValue?.(value);
    p.onInput?.(value);
    p.onChange?.(value);
  };
  const disabled = p.disabled || form?.disabled;
  const textarea = p.type === "textarea";
  return (
    <Design
      ref={ref}
      component={textarea ? C.Textarea : C.Input}
      className={classes(
        textarea ? "ui-input is-textarea" : "ui-input",
        p.showPassword
          ? classes("ui-input-password", p.className)
          : p.className,
      )}
      style={p.style}
      properties={{
        value: String(p.modelValue ?? ""),
        type: reveal ? "text" : p.type,
        disabled,
        readOnly: p.readonly,
        placeholder: p.placeholder,
        controlId: p.id,
        ariaLabel: p["aria-label"] || (!field ? p.placeholder : undefined),
        invalid: field?.invalid || p["aria-invalid"],
        autoComplete: p.autoComplete,
        autoFocus: p.autoFocus,
        rows: p.rows || p.autosize?.minRows,
        nativeInputAttributes: {
          "aria-describedby":
            [p["aria-describedby"], field?.errorId].filter(Boolean).join(" ") ||
            undefined,
          maxLength: p.maxLength ? Number(p.maxLength) : undefined,
          min: p.min,
          max: p.max,
          form: p.form,
          name: p.name,
          required: p.required,
        },
        onChange: ({ detail }: any) => emit(detail.value),
        onFocus: p.onFocus,
        onBlur: p.onBlur,
        onKeyDown: ({ detail }: any) => p.onKeyDown?.(detail),
        onKeyUp: p.onKeyUp,
      }}
      prefix={p.prefixIcon && <C.Icon name={iconName(p.prefixIcon)} />}
      suffix={
        (p.showPassword || (p.clearable && p.modelValue && !p.readonly)) && (
          <C.Button
            variant="icon"
            disabled={disabled}
            iconName={
              p.showPassword ? (reveal ? "eye-closed" : "eye") : "close"
            }
            ariaLabel={
              p.showPassword ? (reveal ? "隐藏密码" : "显示密码") : "清空输入"
            }
            onClick={() => {
              if (p.showPassword) setReveal(!reveal);
              else {
                emit("");
                p.onClear?.();
              }
            }}
          />
        )
      }
    />
  );
});
export function UiInputNumber(p: any) {
  return (
    <UiInput
      {...p}
      type="number"
      className={classes("ui-input-number", p.className)}
      onChange={undefined}
      onInput={undefined}
      onUpdateModelValue={(value: string) => {
        const number = value === "" ? undefined : Number(value);
        if (number !== undefined && !Number.isFinite(number)) return;
        const next =
          number === undefined
            ? undefined
            : Math.max(p.min ?? -Infinity, Math.min(p.max ?? Infinity, number));
        p.onUpdateModelValue?.(next);
        p.onChange?.(next);
      }}
    />
  );
}
export function UiSelect(p: any) {
  const field = useContext(fieldContext),
    form = useContext(formContext);
  const options = elements(p.children)
    .filter((item) => item.type === UiOption)
    .map(({ props }, i) => ({
      value: String(i),
      original: props.value,
      label: String(props.label ?? props.value ?? ""),
      disabled: !!props.disabled,
    }));
  const selection = (value: any) =>
    options.find((item) => item.original === value);
  const update = (value: any) => {
    if (
      p.multipleLimit &&
      Array.isArray(value) &&
      value.length > p.multipleLimit
    )
      return;
    p.onUpdateModelValue?.(value);
    p.onChange?.(value);
  };
  const Component = p.allowCreate
    ? C.Autosuggest
    : p.multiple
      ? C.Multiselect
      : C.Select;
  return (
    <div className={classes("ui-select", p.className)} style={p.style}>
      <Component
        disabled={p.disabled || form?.disabled}
        controlId={p.id}
        ariaLabel={
          p["aria-label"] || (!field ? p.placeholder || "请选择" : undefined)
        }
        invalid={field?.invalid}
        placeholder={p.placeholder || "请选择"}
        filteringType={p.filterable ? "auto" : "none"}
        onSearchQuery={p.remoteMethod}
        onFetchMore={p.onFetchMore}
        hasMore={p.hasMore}
        value={p.allowCreate ? String(p.modelValue ?? "") : undefined}
        options={
          p.allowCreate
            ? options.map((item) => ({ ...item, value: String(item.original) }))
            : p.clearable && !p.multiple
              ? [{ value: "__clear__", label: "清空选择" }, ...options]
              : options
        }
        selectedOption={p.multiple ? undefined : selection(p.modelValue)}
        selectedOptions={
          p.multiple && Array.isArray(p.modelValue)
            ? p.modelValue.map(selection).filter(Boolean)
            : undefined
        }
        onChange={({ detail }: any) =>
          update(
            p.allowCreate
              ? detail.value
              : p.multiple
                ? detail.selectedOptions.map((item: any) => item.original)
                : detail.selectedOption.original,
          )
        }
      />
    </div>
  );
}
export function UiCheckboxGroup(p: any) {
  const form = useContext(formContext);
  const values = p.modelValue || [];
  return (
    <checkboxContext.Provider
      value={{
        values,
        disabled: p.disabled || form?.disabled,
        update: (value) => {
          const next = values.includes(value)
            ? values.filter((item: any) => item !== value)
            : [...values, value];
          p.onUpdateModelValue?.(next);
          p.onChange?.(next);
        },
      }}
    >
      <div className={classes("ui-checkbox-group", p.className)}>
        {p.children}
      </div>
    </checkboxContext.Provider>
  );
}
export function UiCheckbox(p: any) {
  const group = useContext(checkboxContext),
    form = useContext(formContext),
    field = useContext(fieldContext);
  const value = p.value ?? p.label;
  return (
    <span className={classes("ui-checkbox", p.className)}>
      <C.Checkbox
        checked={group ? group.values.includes(value) : !!p.modelValue}
        indeterminate={p.indeterminate}
        disabled={p.disabled || group?.disabled || form?.disabled}
        controlId={p.id}
        ariaLabel={p["aria-label"]}
        onChange={({ detail }: any) => {
          if (group) group.update(value);
          else {
            p.onUpdateModelValue?.(detail.checked);
            p.onChange?.(detail.checked);
          }
        }}
      >
        {p.children || p.label}
      </C.Checkbox>
    </span>
  );
}
export function UiRadioGroup(p: any) {
  const form = useContext(formContext);
  const name = useControlId("radio");
  return (
    <radioContext.Provider
      value={{
        value: p.modelValue,
        name,
        disabled: p.disabled || form?.disabled,
        update: (value) => {
          p.onUpdateModelValue?.(value);
          p.onChange?.(value);
        },
      }}
    >
      <div className={classes("ui-radio-group", p.className)} role="radiogroup">
        {p.children}
      </div>
    </radioContext.Provider>
  );
}
export function UiRadio(p: any) {
  const group = useContext(radioContext);
  const value = p.value ?? p.label;
  return (
    <span className="ui-radio">
      <C.RadioButton
        checked={group?.value === value}
        name={group?.name}
        value={JSON.stringify(value)}
        disabled={p.disabled || group?.disabled}
        onSelect={() => group?.update(value)}
      >
        {p.children || p.label}
      </C.RadioButton>
    </span>
  );
}
export const UiRadioButton = UiRadio;
export function UiSwitch(p: any) {
  const form = useContext(formContext),
    field = useContext(fieldContext);
  return (
    <span className={classes("ui-switch", p.className)}>
      <C.Toggle
        checked={!!p.modelValue}
        disabled={p.disabled || form?.disabled}
        ariaLabel={p["aria-label"]}
        controlId={p.id}
        onChange={({ detail }: any) => {
          p.onUpdateModelValue?.(detail.checked);
          p.onChange?.(detail.checked);
        }}
      >
        {p.children}
      </C.Toggle>
    </span>
  );
}
export const UiTag = (p: any) => (
  <span className={classes("ui-tag", p.className)}>
    <C.StatusIndicator type={status(p.type)}>{p.children}</C.StatusIndicator>
  </span>
);
export function UiAlert(p: any) {
  const [open, setOpen] = useState(true);
  return open ? (
    <div className={classes("ui-alert", p.className)}>
      <C.Alert
        type={p.type || "info"}
        header={p.title}
        dismissible={p.closable !== false}
        onDismiss={() => {
          setOpen(false);
          p.onClose?.();
        }}
      >
        {p.children}
      </C.Alert>
    </div>
  ) : null;
}
export const UiCard = (p: any) => (
  <div className={classes("ui-card", p.className)}>
    <C.Container {...p} />
  </div>
);
export const UiEmpty = (p: any) => (
  <div className={classes("kube-empty", p.className)}>
    {p.description || "暂无数据"}
  </div>
);
export const UiSkeleton = (_: any) => (
  <C.Spinner size="large" ariaLabel="正在加载" />
);
export const UiProgress = (p: any) => (
  <C.ProgressBar
    value={Math.max(0, Math.min(100, p.percentage || 0))}
    label="执行进度"
    status={
      p.status === "exception"
        ? "error"
        : p.percentage >= 100
          ? "success"
          : "in-progress"
    }
    additionalInfo={
      p.showText ? Math.round(p.percentage || 0) + "%" : undefined
    }
  />
);
export function UiTabs(p: any) {
  const [local, setLocal] = useState<string>();
  const panes = elements(p.children).filter((item) => item.type === UiTabPane);
  return (
    <div
      className={classes("ui-tabs", p.className)}
      role={p.tabListLabel ? "tablist" : undefined}
      aria-label={p.tabListLabel}
      onKeyDown={
        p.tabListLabel
          ? (event) => {
              const direction =
                event.key === "ArrowRight"
                  ? 1
                  : event.key === "ArrowLeft"
                    ? -1
                    : 0;
              if (!direction) return;
              const tabs = Array.from(
                event.currentTarget.querySelectorAll<HTMLButtonElement>(
                  '[role="tab"]:not(:disabled)',
                ),
              );
              const current = tabs.findIndex((tab) => tab === event.target);
              if (current === -1) return;
              event.preventDefault();
              const next =
                tabs[(current + direction + tabs.length) % tabs.length];
              next?.focus();
              next?.click();
            }
          : undefined
      }
    >
      <C.Tabs
        activeTabId={String(
          p.modelValue ?? local ?? panes[0]?.props.name ?? "",
        )}
        tabs={panes.map(({ props }) => ({
          id: String(props.name),
          label: props.slotLabel || props.label,
          disabled: props.disabled,
          content: props.children,
        }))}
        onChange={({ detail }: any) => {
          const id =
            panes.find(({ props }) => String(props.name) === detail.activeTabId)
              ?.props.name ?? detail.activeTabId;
          setLocal(id);
          p.onUpdateModelValue?.(id);
          p.onTabChange?.(id);
        }}
      />
    </div>
  );
}
function dropdownItems(children: React.ReactNode): React.ReactElement<any>[] {
  return elements(children).flatMap((item) =>
    item.type === UiDropdownMenu
      ? dropdownItems(item.props.children)
      : item.type === UiDropdownItem
        ? [item]
        : [],
  );
}
export function UiDropdown(p: any) {
  const items = dropdownItems(p.dropdown);
  const label = contentText(p.children).trim();
  return (
    <span className={classes("ui-dropdown", p.className)}>
      <C.ButtonDropdown
        items={items.map(({ props }, i) => ({
          id: String(i),
          text: contentText(props.children),
          disabled: props.disabled,
          iconName:
            props.destructive ||
            /delete|remove|revoke/.test(String(props.command))
              ? "remove"
              : /edit/.test(String(props.command))
                ? "edit"
                : props.command === "test"
                  ? "link"
                  : props.iconName,
        }))}
        disabled={p.disabled}
        ariaLabel={p["aria-label"] || label || "更多操作"}
        variant={label ? "normal" : "icon"}
        iconName={label ? "chevron-down" : "ellipsis"}
        onItemClick={(event: any) => {
          const item = items[Number(event.detail.id)]?.props;
          if (!item || item.disabled) return;
          p.onCommand?.(item.command);
          item.onClick?.(event);
        }}
      >
        {label || undefined}
      </C.ButtonDropdown>
    </span>
  );
}
export function UiRowActions(p: any) {
  const items = dropdownItems(p.children);
  if (!items.length) return null;
  return (
    <div className="ui-row-actions">
      <UiDropdown
        dropdown={items}
        aria-label={p.label || "更多操作"}
        onCommand={p.onCommand}
      />
    </div>
  );
}
export function UiPopover(p: any) {
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    if (p.visible === false) setRevision((value) => value + 1);
  }, [p.visible]);
  return (
    <C.Popover
      key={revision}
      header={p.title || "详情"}
      content={p.children || p.content}
      trigger={p.trigger}
      width={p.width}
      position="bottom-start"
    >
      {p.reference || <UiButton>{p.title || "查看详情"}</UiButton>}
    </C.Popover>
  );
}
export { Tooltip as UiTooltip } from "./Tooltip";
export const UiDescriptions = (p: any) => (
  <C.KeyValuePairs
    columns={p.column || 2}
    items={elements(p.children)
      .filter((item) => item.type === UiDescriptionsItem)
      .map(({ props }) => ({ label: props.label, value: props.children }))}
  />
);
export const UiCollapse = (p: any) => (
  <div className="ui-collapse">{p.children}</div>
);
export const UiCollapseItem = (p: any) => (
  <C.ExpandableSection headerText={p.slotTitle || p.title}>
    {p.children}
  </C.ExpandableSection>
);
export const UiUpload = (p: any) => (
  <C.FileUpload
    disabled={p.disabled}
    onChange={({ detail }: any) => {
      const file = detail.value[0];
      if (file) p.onChange?.({ raw: file, name: file.name });
    }}
  />
);
export const UiPageHeader = observer(function UiPageHeader(p: any) {
  const [intro, ...actions] = elements(p.children);
  const headings = elements(intro?.props.children);
  const label = headings.find(
    (item) => item.type === "h1" || item.type === "h2",
  )?.props.children;
  const description = headings.find((item) => item.type === "p")?.props
    .children;
  return (
    <div className={classes("ao-heading", p.className)}>
      <C.Header
        variant="h1"
        iconName={p.iconName}
        iconSize={p.iconSize}
        description={description}
        actions={<div className="resource-region-actions">{actions}</div>}
      >
        {label ?? intro}
      </C.Header>
    </div>
  );
});

export { Design, C };
