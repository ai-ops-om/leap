import { observer } from "mobx-react-lite";
import { useController, modelCell, each } from "../state";
import { UiSelect, UiOption, UiInput, UiButton } from "../ui";
import { Plus, X as Close } from "../kube-design/icons";
export type TargetRow = { protocol: string; address: string };
type Props = { modelValue: TargetRow[] } & Record<string, any>;
export default observer(function TargetRowsEditor(incoming: Props) {
  return useController(incoming, null, (props, emit) => {
    const protocols = ["https://", "http://"];
    const rows = modelCell(props, emit);
    function update(index: number, field: keyof TargetRow, value: string) {
      rows.value = rows.value.map((row, i) =>
        i === index ? { ...row, [field]: value } : row,
      );
    }
    function remove(index: number) {
      rows.value = rows.value.filter((_, i) => i !== index);
    }
    return () => (
      <>
        <div className={"console-target-rows"}>
          {each(rows.value, (row, index) => (
            <div className={"console-target-editor"} key={index}>
              <UiSelect
                modelValue={row.protocol}
                aria-label={"协议"}
                onUpdateModelValue={(event: any) => {
                  update(index, "protocol", String(event));
                }}
              >
                {each(protocols, (protocol) => (
                  <UiOption label={protocol} value={protocol} key={protocol} />
                ))}
              </UiSelect>
              <UiInput
                modelValue={row.address}
                placeholder={"目标域名或地址"}
                onUpdateModelValue={(event: any) => {
                  update(index, "address", String(event));
                }}
              />
              <UiButton
                text={true}
                icon={Close}
                aria-label={"移除目标"}
                onClick={(event: any) => {
                  remove(index);
                }}
              />
            </div>
          ))}
          <UiButton
            icon={Plus}
            onClick={(event: any) => {
              rows.value = [
                ...rows.value,
                { protocol: "https://", address: "" },
              ];
            }}
          >
            {"添加目标"}
          </UiButton>
        </div>
      </>
    );
  });
});
