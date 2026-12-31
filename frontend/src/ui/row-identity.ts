export function createRowIdentity(
  option: () => string | ((row: any) => unknown) | undefined,
) {
  const objects = new WeakMap<object, string>();
  let next = 0;
  return (row: any) => {
    const configured = option();
    const explicit =
      typeof configured === "function"
        ? configured(row)
        : typeof configured === "string"
          ? configured.split(".").reduce((value, key) => value?.[key], row)
          : undefined;
    const stable = explicit ?? row?.id ?? row?.ID ?? row?.domain;
    if (stable != null) return String(stable);
    if (row && typeof row === "object") {
      if (!objects.has(row)) objects.set(row, "object-" + ++next);
      return objects.get(row)!;
    }
    return typeof row + ":" + String(row);
  };
}
