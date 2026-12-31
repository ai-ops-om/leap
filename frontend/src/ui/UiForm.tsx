import {
  forwardRef,
  useContext,
  useEffect,
  useImperativeHandle,
  useRef,
  useState,
} from "react";
import { FormField, SpaceBetween } from "../kube-design/catalog";
import { fieldContext, formContext, valueAt } from "./context";
import { useControlId } from "./identifiers";

export const UiForm = forwardRef<any, any>(function UiForm(p, ref) {
  const checks = useRef(new Map<string, () => boolean>());
  useImperativeHandle(
    ref,
    () => ({
      async validate() {
        if ([...checks.current.values()].map((check) => check()).every(Boolean))
          return true;
        queueMicrotask(() =>
          document.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus(),
        );
        throw new Error("请检查必填项");
      },
    }),
    [],
  );
  return (
    <form
      className={["ui-form", p.disabled && "is-disabled", p.className]
        .filter(Boolean)
        .join(" ")}
      id={p.id}
      noValidate={!p.nativeValidation}
      onSubmit={p.onSubmit}
    >
      <formContext.Provider
        value={{
          model: p.model,
          disabled: p.disabled,
          register: (id, check) => {
            checks.current.set(id, check);
            return () => {
              checks.current.delete(id);
            };
          },
        }}
      >
        <SpaceBetween size="l">{p.children}</SpaceBetween>
      </formContext.Provider>
    </form>
  );
});
export function UiFormItem(p: any) {
  const id = useControlId(),
    form = useContext(formContext);
  const [localError, setLocalError] = useState("");
  const error = p.error || localError;
  const errorId = error ? id + "-error" : undefined;
  useEffect(
    () =>
      form?.register(id, () => {
        const value = p.prop ? valueAt(form.model, p.prop) : undefined;
        const rule = p.rules?.find((entry: any) => entry.required);
        const invalid = !!(
          p.prop &&
          rule &&
          (value == null ||
            value === "" ||
            (Array.isArray(value) && !value.length))
        );
        setLocalError(
          invalid ? rule.message || "请填写" + (p.label || "此项") : "",
        );
        return !invalid;
      }),
    [form, id, p.prop, p.rules, p.label],
  );
  return (
    <div
      hidden={p.hidden}
      style={p.style}
      className={["ui-form-item", p.className].filter(Boolean).join(" ")}
    >
      <fieldContext.Provider value={{ id, invalid: !!error, errorId }}>
        <FormField
          controlId={id}
          label={p.slotLabel || p.label}
          info={p.info}
          errorText={error}
          errorId={errorId}
        >
          {p.children}
        </FormField>
      </fieldContext.Provider>
    </div>
  );
}
