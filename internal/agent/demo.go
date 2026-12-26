package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"alwayson/internal/core"
)

// Demo is an explicit offline teaching fixture, not a language model.
type Demo struct{}

func (Demo) Name() string { return "demo" }

type calculation struct {
	Goods    int `json:"goods"`
	Shipping int `json:"shipping"`
}

func (Demo) Run(_ context.Context, in core.Turn, t *core.Tools) (core.Output, error) {
	e := in.Event
	send := func(s string) (core.Output, error) { return core.Output{Outcome: "send", Message: s}, nil }
	if w := in.Work; w != nil {
		final := w.Version > 0
		text := "离线演示 · 已记录目标\n" + w.Goal
		if final {
			text += "\nDEMO_COMPLETE\n"
		}
		err := t.Write(w.Output, text)
		return core.Output{Outcome: "silent", Point: &core.Checkpoint{Summary: "演示分段执行", Done: final}}, err
	}
	switch e.Type {
	case "demo.watch":
		err := t.Follow(core.Schedule{Key: "quote-" + e.Thread, Due: in.Now.Add(time.Hour), Instruction: "T42 报价尚未收到。", CancelOn: "mail.received"})
		return core.Output{Outcome: "silent"}, err
	case "timer.due":
		return send(fmt.Sprint(e.Payload["instruction"]))
	case "demo.quote", "mail.received":
		var quote calculation
		data, err := json.Marshal(e.Payload)
		if err != nil {
			return core.Output{}, err
		}
		if err = json.Unmarshal(data, &quote); err != nil {
			return core.Output{}, err
		}
		if quote.Goods == 0 {
			quote = calculation{8800, 350}
		}
		file := "inputs/" + e.ID + ".json"
		if quote.Goods < 0 || quote.Shipping < 0 {
			return core.Output{}, fmt.Errorf("invalid demo amounts")
		}
		data, err = json.Marshal(quote)
		if err != nil {
			return core.Output{}, err
		}
		if err = t.Write(file, string(data)); err != nil {
			return core.Output{}, err
		}
		request := core.Ask{
			Key: e.ID + "/basis", Context: fmt.Sprintf("T42 货款 %d 元，运费 %d 元。含运费便于比较到货成本。", quote.Goods, quote.Shipping),
			Items: []core.Item{{ID: "basis", Type: "single", Required: true, Title: "对照表采用哪种报价口径？",
				Options: []core.Option{{ID: "landed", Label: fmt.Sprintf("含运费 %d 元", quote.Goods+quote.Shipping), Recommended: true}, {ID: "goods", Label: fmt.Sprintf("只计货款 %d 元", quote.Goods)}}}},
			Resume: core.Resume{Work: "work/" + e.ID + ".json", Step: "write_table"}, Attachments: []string{file},
		}
		return core.Output{Outcome: "ask", Request: &request}, nil
	case "question.answered":
		for _, q := range in.Thread.Questions {
			if q.ID != e.Payload["question_id"] || q.Reply == nil {
				continue
			}
			if q.Request.Resume.Step != "write_table" || len(q.Request.Attachments) == 0 || len(q.Reply.Choices) == 0 {
				break
			}
			choice := q.Reply.Choices[0]
			if len(choice.Selected) == 0 {
				return send("已记录补充内容。离线演示无法解释自由文本，没有写入报价。")
			}
			text, err := t.Read(q.Request.Attachments[0])
			if err != nil {
				return core.Output{}, err
			}
			var quote calculation
			if err = json.Unmarshal([]byte(text), &quote); err != nil {
				return core.Output{}, err
			}
			cost := quote.Goods
			basis := "只计货款"
			switch choice.Selected[0] {
			case "landed":
				cost += quote.Shipping
				basis = "含运费"
			case "goods":
			default:
				return send("未知口径，保留原始答复。")
			}
			csv := fmt.Sprintf("供应商,口径,比较金额,货款,运费,答复ID\nT42,%s,%d,%d,%d,%s\n", basis, cost, quote.Goods, quote.Shipping, q.Reply.ID)
			if err = t.Write("artifacts/comparison.csv", csv); err != nil {
				return core.Output{}, err
			}
			if err = t.Write(q.Request.Resume.Work, fmt.Sprintf(`{"state":"done","answer_id":%q,"amount":%d}`, q.Reply.ID, cost)); err != nil {
				return core.Output{}, err
			}
			return send(fmt.Sprintf("已按「%s」写入 %d 元，见 artifacts/comparison.csv。", basis, cost))
		}
		return send("已记录答复。")
	default:
		return send(fmt.Sprintf("离线演示已收到「%v」。可用报价演示体验跨会话提问。", e.Payload["text"]))
	}
}
