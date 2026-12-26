import { App } from "antd";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

export type Project = {
  project_id: string;
  title: string;
  status: "active" | "paused" | "frozen";
  owner?: string;
  pending: number;
  waiting: number;
  failed: number;
  revision: number;
  next_timer?: string;
};
export type Item = {
  id: string;
  title: string;
  type: "single" | "multiple" | "text";
  description?: string;
  required: boolean;
  allow_other?: boolean;
  options?: {
    id: string;
    label: string;
    recommended?: boolean;
    description?: string;
  }[];
};
export type Question = {
  question_id: string;
  question_rev: number;
  thread_id: string;
  state: string;
  asked_at: string;
  request: { context: string; questions: Item[]; attachments?: string[] };
  reply?: { answers: Choice[] };
};
export type Choice = { id: string; selected?: string[]; text?: string };
export type Entry = {
  event_id: string;
  thread_id: string;
  payload: { text?: string; question_id?: string };
  type: string;
  state: string;
  occurred_at: string;
  error?: string;
};
export type Message = {
  notification_id: string;
  event_id?: string;
  thread_id: string;
  kind: string;
  text: string;
  state: string;
  at: string;
  question_id?: string;
};
export type Timer = {
  thread_id: string;
  timer_id: string;
  instruction: string;
  version: number;
  state: string;
  due_at: string;
  every_seconds?: number;
  daily?: string;
};
export type Run = {
  run_id: string;
  event_id: string;
  thread_id: string;
  model: string;
  state: string;
  outcome?: string;
  error?: string;
  started_at: string;
  tokens?: number;
};
export type Doc = {
  path: string;
  revision: number;
  bytes: number;
  source: string;
  sha256: string;
};
export const when = (v: string) =>
  new Date(v).toLocaleString("zh-CN", {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
  });
export async function request<T>(
  path: string,
  method = "GET",
  body?: unknown,
): Promise<T> {
  const res = await fetch("/api" + path, {
    method,
    headers: {
      "Content-Type":
        body instanceof Blob ? "application/zip" : "application/json",
    },
    body: body instanceof Blob ? body : JSON.stringify(body),
  });
  if (!res.ok) {
    const info = await res.json().catch(() => ({}));
    throw new Error(info.error || "请求失败 " + res.status);
  }
  return res.json();
}
export function useData<T>(path: string, interval: number | false = 3000) {
  return useQuery({
    queryKey: [path],
    queryFn: () => request<T>(path),
    refetchInterval: interval,
    retry: 1,
  });
}
export function useActions() {
  const client = useQueryClient();
  const { message } = App.useApp();
  const mutation = useMutation({
    mutationFn: ({
      path,
      body,
      method,
    }: {
      path: string;
      body?: unknown;
      method?: string;
    }) => request<Project>(path, method ?? "POST", body),
    onSuccess: () => client.invalidateQueries(),
    onError: (err) => message.error(err.message),
  });
  return {
    busy: mutation.isPending,
    submit: (
      path: string,
      body?: unknown,
      method = "POST",
      after?: (p: Project) => void,
    ) => mutation.mutate({ path, body, method }, { onSuccess: after }),
  };
}

export const clock = (v: string) =>
  new Date(v).toLocaleTimeString("zh-CN", {
    hour: "2-digit",
    minute: "2-digit",
  });
export const threadRule = {
  pattern: /^[a-zA-Z0-9_-][a-zA-Z0-9._-]{0,40}$/,
  message: "请输入英文、数字、下划线或短横线",
};
export const uid = () =>
  Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) =>
    byte.toString(16).padStart(2, "0"),
  ).join("");
