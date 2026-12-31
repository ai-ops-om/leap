import React from "react";
import { observer } from "mobx-react-lite";
import { useController, cell, watch } from "../state";
import { UiDialog as UiModal } from "./UiModal";
import { UiButton } from "./index";
import { UiInput } from "./index";
import { confirmation, UiMessageBox } from "./messages";

type Props = {} & Record<string, any>;
export default observer(function ConfirmHost(incoming: Props) {
  return useController(incoming, null, (props) => {
    const value = cell(""),
      error = cell("");
    watch(confirmation, (current) => {
      value.value = current?.options.inputValue || "";
      error.value = "";
    });
    function canConfirm() {
      const current = confirmation.value;
      return (
        !!current &&
        current.options.showConfirmButton !== false &&
        (current.options.inputExpected === undefined ||
          value.value === current.options.inputExpected)
      );
    }
    function confirm() {
      const current = confirmation.value;
      if (!current || !canConfirm()) return;
      if (current.prompt) {
        const rule = current.options.inputPattern;
        if (rule && !rule.test(value.value)) {
          error.value = current.options.inputErrorMessage || "请输入有效内容";
          return;
        }
        const check = current.options.inputValidator?.(value.value);
        if (check === false || typeof check === "string") {
          error.value = typeof check === "string" ? check : "请输入有效内容";
          return;
        }
      }
      confirmation.value = undefined;
      current.resolve(
        current.prompt ? { value: value.value, action: "confirm" } : "confirm",
      );
    }
    return () => (
      <>
        <UiModal
          modelValue={!!confirmation.value}
          title={confirmation.value?.title}
          header={
            confirmation.value?.options.userDelete ? (
              <span className="ui-delete-confirm__heading">
                <svg viewBox="0 0 20 20" aria-hidden="true">
                  <circle cx="10" cy="10" r="10" fill="currentColor" />
                  <path
                    d="m5.5 5.5 9 9m0-9-9 9"
                    stroke="#fff"
                    strokeWidth="1.8"
                  />
                </svg>
                {confirmation.value.title}
              </span>
            ) : undefined
          }
          width={confirmation.value?.options.destructive ? "504px" : "460px"}
          showClose={!confirmation.value?.options.userDelete}
          closeIconSize={24}
          closeOnClickModal={false}
          onUpdateModelValue={(open: boolean) => {
            if (!open) UiMessageBox.close();
          }}
          className={[
            "ui-confirm",
            confirmation.value?.options.destructive &&
              "ui-delete-confirm console-edit-dialog",
            confirmation.value?.options.userDelete && "ui-delete-confirm--user",
          ]
            .filter(Boolean)
            .join(" ")}
          footer={
            <React.Fragment>
              <UiButton
                onClick={(event: any) => {
                  UiMessageBox.close("cancel");
                }}
              >
                {confirmation.value?.options.cancelButtonText || "取消"}
              </UiButton>
              {confirmation.value?.options.showConfirmButton !== false ? (
                <UiButton
                  variant={"primary"}
                  className={
                    confirmation.value?.options.destructive
                      ? "ui-delete-confirm__submit"
                      : undefined
                  }
                  disabled={!canConfirm()}
                  onClick={confirm}
                >
                  {confirmation.value?.options.confirmButtonText || "确认"}
                </UiButton>
              ) : null}
            </React.Fragment>
          }
        >
          {confirmation.value ? (
            <div className="ui-confirm__content">
              <p className={"ui-confirm__message"}>
                {confirmation.value.options.userDelete ? (
                  <>
                    请输入
                    {confirmation.value.options.batchDelete
                      ? "以下用户名称（用顿号分隔）"
                      : "用户名称"}{" "}
                    <strong>{confirmation.value.options.inputExpected}</strong>{" "}
                    以确认您了解此操作的风险。
                  </>
                ) : (
                  confirmation.value.message
                )}
              </p>
              {confirmation.value.prompt ? (
                <UiInput
                  modelValue={value.value}
                  onUpdateModelValue={(nextValue: any) => {
                    value.value = nextValue;
                  }}
                  type={confirmation.value.options.inputType || "text"}
                  placeholder={confirmation.value.options.inputPlaceholder}
                  aria-label={
                    confirmation.value.options.inputLabel ||
                    confirmation.value.message
                  }
                  autoComplete="off"
                  autoFocus={true}
                  onKeyDown={(event: any) => {
                    if (
                      event.key !== "Enter" ||
                      event.isComposing ||
                      event.keyCode === 229
                    )
                      return;
                    event.preventDefault();
                    (confirm as (...args: any[]) => any)(event);
                  }}
                />
              ) : null}
              {error.value ? (
                <p role={"alert"} className={"ui-field-error"}>
                  {error.value}
                </p>
              ) : null}
            </div>
          ) : null}
        </UiModal>
      </>
    );
  });
});
