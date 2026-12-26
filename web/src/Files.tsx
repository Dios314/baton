import {
  Alert,
  Avatar,
  Button,
  Drawer,
  Flex,
  Grid,
  Space,
  Table,
  Tooltip,
  Typography,
} from "antd";
import {
  Braces,
  Download,
  FileSpreadsheet,
  FileText,
  FileCode,
  Maximize2,
} from "lucide-react";
import Papa from "papaparse";
import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { request, type Doc } from "./api";

export function download(blob: Blob, name: string) {
  const a = document.createElement("a");
  a.href = URL.createObjectURL(blob);
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(a.href), 5000);
}
export function FileIcon({ path }: { path: string }) {
  if (path.endsWith(".csv")) return <FileSpreadsheet className="sheet-icon" />;
  if (path.endsWith(".json")) return <Braces className="json-icon" />;
  if (path === "AGENTS.md") return <FileCode className="config-icon" />;
  return <FileText className="doc-icon" />;
}
type FileData = { file: Doc; content: string };
function useFile(base: string, path: string, revision?: number) {
  const url = base + "/file?path=" + encodeURIComponent(path);
  // The file endpoint serves the current version. A newer write may arrive
  // between listing a document and loading its content.
  return useQuery({
    queryKey: [url, revision],
    queryFn: () => request<FileData>(url),
    select: (data) => {
      if (revision !== undefined && data.file.revision !== revision)
        throw new Error("文件已更新，请从项目文件中打开最新版本。");
      return data;
    },
  });
}
function save(file: FileData) {
  download(
    new Blob([file.content], { type: "text/plain;charset=utf-8" }),
    file.file.path.split("/").at(-1)!,
  );
}
export function FileDrawer({
  base,
  path,
  revision,
  close,
}: {
  base: string;
  path: string;
  revision?: number;
  close: () => void;
}) {
  const file = useFile(base, path, revision);
  return (
    <Drawer
      open
      size={660}
      onClose={close}
      title={
        <Space>
          <FileIcon path={path} />
          <Typography.Text style={{ overflowWrap: "anywhere" }}>
            {path}
          </Typography.Text>
        </Space>
      }
      loading={file.isLoading}
      extra={
        file.data &&
        !file.error && (
          <Button
            type="text"
            title="下载文件"
            icon={<Download />}
            onClick={() => save(file.data!)}
          />
        )
      }
    >
      {file.error ? (
        <Alert type="error" title={file.error.message} />
      ) : (
        <>
          {path.endsWith(".csv") && file.data && (
            <Sheet content={file.data.content} />
          )}
          <Typography.Paragraph copyable className="file-text">
            {file.data?.content}
          </Typography.Paragraph>
        </>
      )}
    </Drawer>
  );
}

function Sheet({
  content,
  compact = false,
}: {
  content: string;
  compact?: boolean;
}) {
  const narrow = !Grid.useBreakpoint().sm;
  const [headers, ...rows] = useMemo(
    () =>
      Papa.parse<string[]>(content, {
        skipEmptyLines: true,
        preview: compact ? 4 : 21,
      }).data,
    [content, compact],
  );
  if (!headers || !rows.length) return null;
  const columns = headers
    .slice(0, compact ? (narrow ? 3 : 5) : 12)
    .map((name, index) => ({
      title: name,
      key: index,
      dataIndex: index,
      ellipsis: true,
      render: (v: string) =>
        /^\d+(\.\d{1,2})?$/.test(v) && /金额|货款|运费/.test(name) ? (
          <strong>{Number(v).toLocaleString("zh-CN")}</strong>
        ) : (
          v
        ),
    }));
  return (
    <Table
      className="sheet"
      size="small"
      columns={columns}
      dataSource={rows.map((cells, i) =>
        Object.assign({ key: String(i) }, cells),
      )}
      pagination={false}
      scroll={{ x: columns.length * (narrow ? 78 : 94) }}
    />
  );
}
export function Artifact({
  base,
  doc,
  view,
}: {
  base: string;
  doc: Doc;
  view: (path: string) => void;
}) {
  const { data, error } = useFile(base, doc.path, doc.revision);
  const csv = doc.path.endsWith(".csv");
  return (
    <div className="artifact">
      <Flex align="center" gap={10} className="artifact-title">
        <Avatar
          shape="square"
          className={csv ? "green" : "iris"}
          icon={<FileIcon path={doc.path} />}
        />
        <Flex vertical className="artifact-meta">
          <Button type="link" onClick={() => view(doc.path)}>
            {doc.path.split("/").at(-1)}
          </Button>
          <small>
            {csv ? "CSV 表格" : "项目文件"} · {doc.bytes.toLocaleString()} B
          </small>
        </Flex>
        <Tooltip title="查看文件">
          <Button
            type="text"
            aria-label="查看文件"
            icon={<Maximize2 />}
            onClick={() => view(doc.path)}
          />
        </Tooltip>
        <Tooltip title="下载">
          <Button
            type="text"
            aria-label="下载"
            icon={<Download />}
            disabled={!data || !!error}
            onClick={() => data && save(data)}
          />
        </Tooltip>
      </Flex>
      {csv && data && !error && <Sheet content={data.content} compact />}
      {error && <Alert type="warning" title={error.message} />}
    </div>
  );
}
