import { Button, DatePicker, Form, Input, Modal, Flex } from "antd";
import dayjs from "dayjs";
import { useActions, threadRule, uid } from "./api";

export default function ScheduleModal({
  base,
  thread,
  close,
}: {
  base: string;
  thread: string;
  close: () => void;
}) {
  const { submit, busy } = useActions();
  return (
    <Modal title="添加跟进" open onCancel={close} footer={null}>
      <Form
        layout="vertical"
        initialValues={{ thread }}
        onFinish={(v) =>
          submit(
            base + "/timers",
            {
              key: uid(),
              thread_id: v.thread,
              instruction: v.instruction,
              due_at: v.date.toISOString(),
            },
            "POST",
            close,
          )
        }
      >
        <Form.Item
          label="线程"
          name="thread"
          rules={[{ required: true }, threadRule]}
        >
          <Input />
        </Form.Item>
        <Form.Item
          label="跟进内容"
          name="instruction"
          rules={[{ required: true, whitespace: true }]}
        >
          <Input.TextArea rows={3} placeholder="到时要检查或提醒什么？" />
        </Form.Item>
        <Form.Item
          label="本地时间"
          name="date"
          rules={[
            { required: true },
            {
              validator: (_, v) =>
                !v || v.isAfter(dayjs())
                  ? Promise.resolve()
                  : Promise.reject(new Error("请选择未来时间")),
            },
          ]}
        >
          <DatePicker style={{ width: "100%" }} showTime showNow={false} />
        </Form.Item>
        <Flex gap={8} justify="end">
          <Button onClick={close}>取消</Button>
          <Button type="primary" loading={busy} htmlType="submit">
            保存安排
          </Button>
        </Flex>
      </Form>
    </Modal>
  );
}
