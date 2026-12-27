import { Alert, Button, Card, Checkbox, Flex, Form, Input, Radio, Typography } from 'antd'
import { useMutation } from '@tanstack/react-query'
import { MessageCircleQuestion } from 'lucide-react'
import { post, projectPath, type Choice, type Question } from './api'

export function QuestionCard({
  project,
  question: q,
  refresh,
}: {
  project: string
  question: Question
  refresh: () => void
}) {
  const send = useMutation({
    mutationFn: (answers: Choice[]) =>
      post(projectPath(project) + 'questions/' + encodeURIComponent(q.question_id) + '/answer', {
        question_id: q.question_id,
        question_rev: q.question_rev,
        answers,
      }),
    onSuccess: refresh,
  })
  const [form] = Form.useForm()
  const open = q.state === 'open'
  return (
    <Card
      size="small"
      className="question"
      title={
        <Flex align="center" gap={8}>
          <MessageCircleQuestion size={18} />
          {open ? '需要你的回答' : q.reply ? '已回答' : '问题已关闭'}
        </Flex>
      }
    >
      <Typography.Paragraph>{q.request.context}</Typography.Paragraph>
      <Form
        layout="vertical"
        form={form}
        onFinish={(values) => {
          const choices = q.request.questions.map((item, index) => {
            const value = values['v' + index]
            return {
              id: item.id,
              text: values['t' + index]?.trim() || undefined,
              selected: typeof value === 'string' ? [value] : value,
            }
          })
          send.mutate(choices.filter((a) => a.text || a.selected?.length))
        }}
      >
        {q.request.questions.map((item, index) => {
          const reply = q.reply?.answers.find((a) => a.id === item.id)
          const options = item.options?.map((o) => ({
            value: o.id,
            label: o.label,
            title: o.description,
          }))
          const text = item.type === 'text' || item.allow_other !== false
          const validate = async () => {
            const selected = form.getFieldValue('v' + index)
            const typed = form.getFieldValue('t' + index)?.trim()
            if (item.required && !selected?.length && !typed) throw Error('请填写回答')
            if (item.type === 'single' && selected && typed) throw Error('请选择一项或填写其他回答')
          }
          return (
            <section key={item.id}>
              <strong>{item.title}</strong>
              {item.description && <p>{item.description}</p>}
              {!open ? (
                <p>
                  {[
                    ...(reply?.selected || []).map((id) => item.options?.find((o) => o.id === id)?.label),
                    reply?.text,
                  ]
                    .filter(Boolean)
                    .join('、')}
                </p>
              ) : (
                <>
                  {item.type !== 'text' && (
                    <Form.Item
                      name={'v' + index}
                      rules={[{ validator: validate }]}
                      validateTrigger="onSubmit"
                    >
                      {item.type === 'single' ? (
                        <Radio.Group
                          options={options}
                          onChange={() => form.setFieldValue('t' + index, undefined)}
                        />
                      ) : (
                        <Checkbox.Group options={options} />
                      )}
                    </Form.Item>
                  )}
                  {text && (
                    <Form.Item
                      name={'t' + index}
                      rules={item.type === 'text' ? [{ validator: validate }] : []}
                    >
                      <Input.TextArea
                        onChange={(e) => {
                          if (item.type === 'single' && e.target.value.trim())
                            form.setFieldValue('v' + index, undefined)
                        }}
                        autoSize
                        placeholder={item.type === 'text' ? '填写回答' : '其他回答'}
                      />
                    </Form.Item>
                  )}
                </>
              )}
            </section>
          )
        })}
        {send.error && <Alert type="error" title={send.error.message} />}
        {open && (
          <Button htmlType="submit" type="primary" loading={send.isPending} disabled={send.isSuccess}>
            提交回答
          </Button>
        )}
      </Form>
    </Card>
  )
}
