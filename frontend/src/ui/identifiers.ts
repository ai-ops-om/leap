import { useState } from "react";
let nextId = 0;
export function useControlId(prefix = "control") {
  return useState(() => prefix + "-" + ++nextId)[0];
}
