import {
  Card,
  Form,
  Radio,
  Checkbox,
  Input,
  Space,
  Tag,
  Button,
  Popconfirm,
  Typography,
  Flex,
  Alert,
} from "antd";
import { CircleHelp, Paperclip, Check } from "lucide-react";
import { useActions, type Choice, type Question } from "./api";
import { useState } from "react";

type Values = Record<string, { selected?: string | string[]; text?: string }>;
export default function QuestionCard({
  q,
  base,
  view,
  locked,
}: {
  q: Question;
  base: string;
  view: (path: string) => void;
  locked: boolean;
}) {
  const { submit, busy } = useActions();
  const [error, setError] = useState("");
  const [form] = Form.useForm<Values>();
  const target = base + "/questions/" + q.question_id;
  function finish(values: Values) {
    const answers: Choice[] = [];
    for (const item of q.request.questions) {
      const value = values[item.id] ?? {};
      const selected = Array.isArray(value.selected)
        ? value.selected
        : value.selected
          ? [value.selected]
          : [];
      const text = value.text?.trim();
      if (!selected.length && !text) {
        if (item.required) {
          setError("请回答「" + item.title + "」");
          return;
        }
        continue;
      }
      answers.push({
        id: item.id,
        selected: selected.length ? selected : undefined,
        text: text || undefined,
      });
    }
    setError("");
    submit(target + "/answer", {
      question_id: q.question_id,
      question_rev: q.question_rev,
      answers,
    });
  }
  return (
    <Card
      className="question-card"
      title={
        <Space>
          <CircleHelp />
          需要你的意见
        </Space>
      }
      extra={
        <Tag color="gold" variant="filled">
          待回答
        </Tag>
      }
    >
      <Typography.Paragraph type="secondary">
        {q.request.context}
      </Typography.Paragraph>
      {q.request.attachments?.map((path, i) => (
        <Button
          key={path}
          style={{ maxWidth: "100%" }}
          size="small"
          type="link"
          icon={<Paperclip />}
          onClick={() => view(path)}
        >
          查看附件 {i + 1}
        </Button>
      ))}
      <Form
        form={form}
        disabled={locked || busy}
        layout="vertical"
        onFinish={finish}
        onValuesChange={() => setError("")}
      >
        {q.request.questions.map((item) => {
          const Group = item.type === "single" ? Radio.Group : Checkbox.Group;
          const Opt = item.type === "single" ? Radio : Checkbox;
          return (
            <Form.Item
              key={item.id}
              required={item.required}
              label={item.title}
              extra={item.description}
            >
              <Flex vertical gap="small">
                {item.type !== "text" && (
                  <Form.Item noStyle name={[item.id, "selected"]}>
                    <Group
                      onChange={() => {
                        if (item.type === "single")
                          form.setFieldValue([item.id, "text"], "");
                      }}
                    >
                      <Flex vertical gap="small">
                        {item.options?.map((opt) => (
                          <Opt value={opt.id} key={opt.id}>
                            <Space wrap>
                              {opt.label}
                              {opt.recommended && (
                                <Tag variant="filled" color="purple">
                                  推荐
                                </Tag>
                              )}
                              {opt.description && (
                                <Typography.Text type="secondary">
                                  {opt.description}
                                </Typography.Text>
                              )}
                            </Space>
                          </Opt>
                        ))}
                      </Flex>
                    </Group>
                  </Form.Item>
                )}
                {(item.type === "text" || item.allow_other !== false) && (
                  <Form.Item noStyle name={[item.id, "text"]}>
                    <Input.TextArea
                      autoSize={{ minRows: 1, maxRows: 6 }}
                      aria-label={item.title}
                      placeholder={
                        item.type === "text"
                          ? "填写答案"
                          : item.type === "single"
                            ? "或填写其他答案"
                            : "可补充说明"
                      }
                      onChange={(e) => {
                        if (item.type === "single" && e.target.value.trim())
                          form.setFieldValue([item.id, "selected"], undefined);
                      }}
                    />
                  </Form.Item>
                )}
              </Flex>
            </Form.Item>
          );
        })}
        {error && <Alert type="warning" title={error} showIcon />}
        <Flex gap="small" wrap>
          <Button
            icon={<Check />}
            type="primary"
            loading={busy}
            htmlType="submit"
          >
            提交答案
          </Button>
          <Popconfirm
            title="关闭后不会执行依赖这个答案的步骤。"
            onConfirm={() =>
              submit(target + "/dismiss", { reason: "用户关闭" })
            }
          >
            <Button>关闭问题</Button>
          </Popconfirm>
        </Flex>
      </Form>
    </Card>
  );
}
