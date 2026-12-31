import {
  Children,
  Fragment,
  isValidElement,
  createContext,
  type ReactElement,
  type ReactNode,
} from "react";

export const formContext = createContext<
  | {
      disabled: boolean;
      model: any;
      register: (id: string, check: () => boolean) => () => void;
    }
  | undefined
>(undefined);
export const fieldContext = createContext<
  { id: string; invalid: boolean; errorId?: string } | undefined
>(undefined);
export const checkboxContext = createContext<
  { values: any[]; disabled: boolean; update: (value: any) => void } | undefined
>(undefined);
export const radioContext = createContext<
  | {
      value: any;
      name: string;
      disabled: boolean;
      update: (value: any) => void;
    }
  | undefined
>(undefined);
export function elements(children: ReactNode): ReactElement<any>[] {
  return Children.toArray(children).flatMap((child) =>
    !isValidElement(child)
      ? []
      : child.type === Fragment
        ? elements(child.props.children)
        : [child],
  );
}
export function contentText(children: ReactNode): string {
  return Children.toArray(children)
    .map((child) =>
      isValidElement<{ children?: ReactNode }>(child)
        ? contentText(child.props.children)
        : String(child),
    )
    .join("");
}
export function valueAt(value: any, path: string) {
  return path.split(".").reduce((v, key) => v?.[key], value);
}
