import { observable, reaction, runInAction, untracked } from "mobx";
import {
  useLayoutEffect,
  useState,
  useImperativeHandle,
  type ReactNode,
  type ReactElement,
  type Ref,
} from "react";

export { reactive, derived, cell, shallowCell } from "./observable-state";

export const nextTick = (callback?: () => unknown) =>
  Promise.resolve().then(callback);

type Reader = (() => any) | { readonly value: any };
export function watch(
  source: Reader | Reader[],
  callback: (current: any, previous: any) => any,
  options?: { immediate?: boolean; deep?: boolean; flush?: string },
) {
  const read = (input: Reader) =>
    typeof input === "function" ? input() : input.value;
  let dispose = () => {};
  let mounted = false;
  onMount(() => {
    mounted = true;
    const evaluate = () =>
      Array.isArray(source) ? source.map(read) : read(source);
    const track = () => {
      const value = evaluate();
      if (options?.deep) JSON.stringify(value);
      return options?.deep ? { value } : value;
    };
    dispose = reaction(
      track,
      (result, previous) => {
        const value = options?.deep ? result?.value : result;
        const old = options?.deep ? previous?.value : previous;
        if (options?.flush === "post")
          queueMicrotask(() => {
            if (mounted) callback(value, old);
          });
        else callback(value, old);
      },
      { fireImmediately: options?.immediate },
    );
  });
  onUnmount(() => {
    mounted = false;
    dispose();
  });
}

type Scope = {
  mount: Array<() => unknown>;
  unmount: Array<() => unknown>;
  exposed?: Record<string, unknown>;
};
let initializing: Scope | undefined;
function scope() {
  if (!initializing)
    throw new Error("Component lifecycle registered outside initialization");
  return initializing;
}
export const onMount = (callback: () => unknown) => {
  scope().mount.push(callback);
};
export const onUnmount = (callback: () => unknown) => {
  scope().unmount.push(callback);
};
export const expose = (value: Record<string, unknown>) => {
  scope().exposed = value;
};

export function eventProp(event: string) {
  const name = event
    .replace(/^update:/, "update-")
    .replace(/[-:]([a-z])/g, (_, letter: string) => letter.toUpperCase());
  return "on" + name[0].toUpperCase() + name.slice(1);
}

export function useController<P extends object>(
  incoming: P,
  ref: Ref<any>,
  initialize: (
    props: P,
    emit: (name: string, ...args: any[]) => void,
  ) => () => ReactElement | null,
) {
  const [controller] = useState(() =>
    untracked(() => {
      const state: Scope = { mount: [], unmount: [] };
      const props = observable.object({ ...incoming }, {}, { deep: false });
      const previous = initializing;
      try {
        initializing = state;
        const render = initialize(props, (name, ...args) =>
          (props as any)[eventProp(name)]?.(...args),
        );
        return { ...state, props, render };
      } finally {
        initializing = previous;
      }
    }),
  );
  useLayoutEffect(() => {
    runInAction(() => {
      for (const key of Object.keys(controller.props)) {
        if (!(key in incoming)) delete (controller.props as any)[key];
      }
      Object.assign(controller.props, incoming);
    });
  });
  useLayoutEffect(() => {
    controller.mount.forEach((callback) => callback());
    return () => {
      controller.unmount.forEach((callback) => callback());
    };
  }, [controller]);
  useImperativeHandle(ref, () => controller.exposed, [controller]);
  return controller.render();
}

export function modelCell<T>(
  props: { modelValue: T },
  emit: (name: string, ...args: any[]) => void,
) {
  return {
    get value() {
      return props.modelValue;
    },
    set value(value: T) {
      emit("update:modelValue", value);
    },
  };
}
type InferredItem<T> = unknown extends T ? any : T;
export function each<T>(
  value: readonly T[],
  render: (item: InferredItem<T>, index: number) => ReactNode,
): ReactNode[];
export function each(
  value: number,
  render: (item: number, index: number) => ReactNode,
): ReactNode[];
export function each<T>(
  value: Record<string, T>,
  render: (item: InferredItem<T>, key: string, index: number) => ReactNode,
): ReactNode[];
export function each(
  value: any,
  render: (item: any, key: any, index: number) => ReactNode,
): ReactNode[];
export function each(
  value: any,
  render: (...args: any[]) => ReactNode,
): ReactNode[] {
  if (Array.isArray(value))
    return value.map((item, index) => render(item, index));
  if (typeof value === "number")
    return Array.from({ length: Math.max(0, value) }, (_, index) =>
      render(index + 1, index),
    );
  return Object.entries(value || {}).map(([key, item], index) =>
    render(item, key, index),
  );
}
export function classNames(...values: unknown[]): string {
  return values
    .flatMap((value) =>
      typeof value === "string"
        ? value
        : Array.isArray(value)
          ? classNames(...value)
          : value && typeof value === "object"
            ? Object.entries(value)
                .filter(([, enabled]) => enabled)
                .map(([name]) => name)
            : [],
    )
    .join(" ");
}

const refHandlers = new WeakMap<object, (element: any) => void>();
export function attachRef<T>(target: { value: T | undefined }) {
  let handler = refHandlers.get(target);
  if (!handler) {
    handler = (element: T | null) => {
      target.value = element ?? undefined;
    };
    refHandlers.set(target, handler);
  }
  return handler;
}
