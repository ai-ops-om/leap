import React, { useState, useRef } from "react";
import {
  UiButton,
  UiDialog,
  UiForm,
  UiFormItem,
  UiInput,
  UiSelect,
  UiOption,
} from "../src/ui";
import { notify } from "./api";
export function useTask() {
  const [busy, setBusy] = useState(false),
    lock = useRef(false);
  async function run(fn) {
    if (lock.current) return;
    lock.current = true;
    setBusy(true);
    try {
      await fn();
    } catch (e) {
      notify(e);
    } finally {
      lock.current = false;
      setBusy(false);
    }
  }
  return [busy, run];
}
export function Field({ label, value, change, help, secret, ...props }) {
  return (
    <UiFormItem label={label}>
      <UiInput
        modelValue={value}
        onUpdateModelValue={change}
        type={secret ? "password" : "text"}
        showPassword={secret}
        autoComplete={secret ? "new-password" : "off"}
        {...props}
      />
      {help && <p className="ao-muted">{help}</p>}
    </UiFormItem>
  );
}
export function Pick({ label, value, change, options, ...props }) {
  return (
    <UiFormItem label={label}>
      <UiSelect
        modelValue={value}
        onUpdateModelValue={change}
        aria-label={label}
        {...props}
      >
        {options.map(([id, name]) => (
          <UiOption key={id} value={id} label={name} />
        ))}
      </UiSelect>
    </UiFormItem>
  );
}
export function Popup({
  title,
  close,
  busy,
  submit,
  label = "保存",
  submitID = "save-dialog",
  children,
  width = 520,
  icon = "pen",
}) {
  return (
    <UiDialog
      modelValue
      title={title}
      headerIconName={icon}
      className="ao-dialog"
      width={width}
      closeOnClickModal={false}
      beforeClose={(done) => {
        if (!busy) done();
      }}
      onClose={close}
      footer={
        <>
          <UiButton disabled={busy} onClick={close}>
            取消
          </UiButton>
          {submit && (
            <UiButton
              id={submitID}
              type="primary"
              loading={busy}
              onClick={submit}
            >
              {label}
            </UiButton>
          )}
        </>
      }
    >
      <UiForm
        disabled={busy}
        onSubmit={(e) => {
          e.preventDefault();
          submit?.();
        }}
      >
        {children}
      </UiForm>
    </UiDialog>
  );
}
