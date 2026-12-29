import assert from 'node:assert/strict'

// Control run transitions independently of the speed of the offline provider.
export async function checkQueue(page, url, { button, chat, choose, pick, send, shot, csv, image }) {
  const scope = { project_id: 'atlas', thread_id: 'review' }
  const at = new Date().toISOString()
  const posts = []
  const actions = []
  const queue = []
  const history = []
  let run = 'first'
  await page.route('**/api/projects/atlas/chat/sessions', (route) =>
    route.fulfill({
      json: [
        {
          ...scope,
          title: '评审',
          updated_at: at,
          turns: 3,
          chat_agent: 'claude',
          state: 'pending',
        },
      ],
    }),
  )
  await page.route('**/api/projects/atlas/threads/review', (route) =>
    route.fulfill({
      json: {
        thread_id: 'review',
        active_chat_run_id: run,
        chat_queue: queue,
        events: [...queue, ...history],
      },
    }),
  )
  await page.route('**/api/projects/atlas/chat', async (route) => {
    const body = route.request().postDataJSON()
    posts.push(body)
    const event = {
      ...scope,
      source: 'chat',
      type: 'user.message',
      state: 'pending',
      occurred_at: at,
      event_id: 'e' + posts.length,
      steer_run_id: body.steer_run_id,
      payload: { text: body.text },
      images: body.images.map((id) => ({ id, name: image.name, bytes: image.buffer.length })),
    }
    queue.push(event)
    await route.fulfill({ json: event })
  })
  await page.route('**/api/projects/atlas/chat/queue', async (route) => {
    const body = route.request().postDataJSON()
    actions.push(body)
    const event = queue.find((e) => e.event_id === body.event_id)
    if (body.action === 'edit') event.payload.text = body.text
    else {
      queue.splice(queue.indexOf(event), 1)
      event.state = body.action === 'cancel' ? 'cancelled' : 'claimed'
      history.push(event)
      if (body.action === 'now') run = undefined
    }
    await route.fulfill({ json: event })
  })

  await page.goto(url + '/?project=atlas&session=review')
  const rows = page.locator('.chat-queue li')
  const row = (text) => rows.filter({ hasText: text })
  const ready = () => page.locator('.editor textarea:not([readonly])').waitFor()
  const steer = page.getByRole('radio', { name: '插话' })
  const later = page.getByRole('radio', { name: '之后发送' })
  await page.getByText(/安全点/).waitFor()
  assert.ok(await steer.isChecked())
  await chat.fill('补充一个条件')
  await button('发送').evaluate((el) => {
    el.click()
    el.click()
  })
  await row('等待插话').waitFor()
  await ready()
  assert.equal(posts.length, 1)
  assert.equal(posts[0].steer_run_id, run)
  assert.equal(await page.locator('.timeline .user-message').count(), 0)
  await page.getByText('之后发送', { exact: true }).click()
  await send('下一轮再看')
  await row('下一轮再看').waitFor()
  await ready()
  assert.ok(!('steer_run_id' in posts[1]))
  await choose('model', 'Test Model')
  assert.ok((await steer.isDisabled()) && (await later.isChecked()))
  await choose('model', '默认')
  assert.ok(await steer.isChecked())
  await pick([csv, image])
  await button('移除 ' + image.name).waitFor()
  assert.ok((await steer.isDisabled()) && (await later.isChecked()))
  await send('文件与截图')
  await row('文件与截图').waitFor()
  await ready()
  assert.ok(!('steer_run_id' in posts[2]))
  await chat.fill('主输入框草稿')
  await shot('queue')
  await page.setViewportSize({ width: 320, height: 660 })
  await button('展开侧栏').waitFor()
  await shot('queue-mobile')
  for (const selector of ['.chat-queue', '.delivery', '.compose']) {
    const [width, content] = await page
      .locator(selector)
      .evaluate((el) => [el.clientWidth, el.scrollWidth])
    assert.ok(content <= width, `${selector}: ${content}px in ${width}px`)
  }
  await row('文件与截图').getByRole('button', { name: '编辑' }).click()
  const edit = page.getByLabel('排队消息内容')
  assert.equal(await edit.inputValue(), '文件与截图')
  await edit.fill('修改后的正文')
  await page.getByRole('button', { name: /保\s*存/ }).evaluate((el) => {
    el.click()
    el.click()
  })
  await row('修改后的正文').waitFor()
  assert.deepEqual(actions, [
    {
      thread_id: 'review',
      event_id: 'e3',
      action: 'edit',
      text: posts[2].text.replace('文件与截图', '修改后的正文'),
    },
  ])
  assert.equal(await row('修改后的正文').locator('.queue-count').innerText(), '2')
  assert.equal(await chat.inputValue(), '主输入框草稿')
  await row('修改后的正文').getByRole('button', { name: '撤回' }).click()
  await button('确认撤回').click()
  await row('修改后的正文').waitFor({ state: 'detached' })
  assert.deepEqual(actions[1], { thread_id: 'review', event_id: 'e3', action: 'cancel' })
  history.push({ ...queue.shift(), state: 'consumed', last_run_id: run })
  await page.getByText('插话已送达').waitFor()
  assert.equal(await rows.count(), 1)
  const now = button('立即发送（停止当前回复）')
  await now.click()
  await button('停止并立即发送').waitFor()
  run = 'second'
  await page.getByText(/消息或当前回复已变化/).waitFor()
  assert.ok(await button('停止并立即发送').isDisabled())
  await page.keyboard.press('Escape')
  await now.click()
  await button('停止并立即发送').click()
  await page.locator('.delivery').waitFor({ state: 'detached' })
  assert.equal(actions.length, 3)
  assert.deepEqual(actions[2], { thread_id: 'review', event_id: 'e2', action: 'now', run_id: 'second' })
  assert.equal(await rows.count(), 0)
  assert.equal(await chat.inputValue(), '主输入框草稿')

  // Navigate away and back during a POST. A later run must not become the
  // retry target, and the other conversation's draft must remain independent.
  run = 'third'
  await page.setViewportSize({ width: 1360, height: 884 })
  await page.getByText(/安全点/).waitFor()
  const release = Promise.withResolvers()
  const path = '**/api/projects/atlas/chat'
  await page.route(
    path,
    async (route) => {
      await release.promise
      await route.fulfill({ status: 409, json: { error: '模拟重试' } })
    },
    { times: 1 },
  )
  const request = page.waitForRequest(path)
  await button('发送').click()
  const original = (await request).postDataJSON()
  try {
    await button('新建会话').click()
    await chat.fill('另一个会话的草稿')
    assert.equal(await page.locator('.delivery').count(), 0)
    await page.goBack()
    await page.getByText(/安全点/).waitFor()
    assert.ok(await button('发送').isDisabled())
    run = 'fourth'
  } finally {
    release.resolve()
  }
  await page.getByText(/发送失败/).waitFor()
  assert.equal(await chat.inputValue(), '主输入框草稿')
  await button('发送').click()
  await row('排队中').waitFor()
  assert.equal(original.steer_run_id, 'third')
  assert.deepEqual(posts.at(-1), original)
  await page.goForward()
  await page.locator('.welcome').waitFor()
  assert.equal(await chat.inputValue(), '另一个会话的草稿')
}
