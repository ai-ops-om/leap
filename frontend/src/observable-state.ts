import { computed, configure, observable } from "mobx";

configure({ enforceActions: "never" });

export const reactive = <T extends object>(value: T): T => observable(value);
export function derived<T>(read: () => T): { readonly value: T };
export function derived<T>(accessors: {
  get: () => T;
  set: (value: T) => void;
}): { value: T };
export function derived<T>(
  source: (() => T) | { get: () => T; set: (value: T) => void },
) {
  const result = computed(typeof source === "function" ? source : source.get);
  return {
    get value() {
      return result.get();
    },
    set value(value: T) {
      if (typeof source !== "function") source.set(value);
    },
  };
}

function createCell<T>(initial: T, deep: boolean) {
  const box = observable.box(initial, { deep });
  return {
    get value(): T {
      return box.get();
    },
    set value(value: T) {
      box.set(value);
    },
  };
}
export function cell<T>(initial: T): { value: T };
export function cell<T = undefined>(): { value: T | undefined };
export function cell<T>(initial?: T) {
  return createCell(initial, true);
}
export const shallowCell = <T>(initial: T) => createCell(initial, false);
