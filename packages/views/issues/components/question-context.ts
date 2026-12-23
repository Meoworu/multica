import { createContext } from "react";
import type { QuestionCard } from "@multica/core/issues";

export type Scope = { ws:string; issue:string; user?:string; items:QuestionCard[]; jump:(id:string)=>void };
export const QuestionContext = createContext<Scope | null>(null);
