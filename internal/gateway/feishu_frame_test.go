package gateway

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// 交叉验证用的黄金样本：由官方 Python SDK 自带的 protobuf 生成代码
// （lark_oapi/ws/pb/pbbp2_pb2.py）序列化得到。用它断言我们的手写编解码
// 与官方实现字节级一致——长连接协议只有官方服务端认，字节不对就连不上。
var goldenDataFrame = []byte{
	8, 210, 9, 16, 177, 209, 249, 214, 3, 24, 100, 32, 1,
	42, 13, 10, 4, 116, 121, 112, 101, 18, 5, 101, 118, 101, 110, 116,
	42, 19, 10, 10, 109, 101, 115, 115, 97, 103, 101, 95, 105, 100, 18, 5, 111, 109, 95, 120, 49,
	66, 18, 123, 34, 104, 101, 108, 108, 111, 34, 58, 34, 228, 184, 150, 231, 149, 140, 34, 125,
}

var goldenPingFrame = []byte{8, 0, 16, 0, 24, 100, 32, 0, 42, 12, 10, 4, 116, 121, 112, 101, 18, 4, 112, 105, 110, 103}

func TestEncodeFrameMatchesOfficialSDK(t *testing.T) {
	f := &Frame{
		SeqID:   1234,
		LogID:   987654321,
		Service: 100,
		Method:  methodData,
		Headers: []FrameHeader{{Key: "type", Value: "event"}, {Key: "message_id", Value: "om_x1"}},
		Payload: []byte(`{"hello":"世界"}`),
	}
	got := EncodeFrame(f)
	if !bytes.Equal(got, goldenDataFrame) {
		t.Fatalf("编码与官方 SDK 不一致\n got=%v\nwant=%v", got, goldenDataFrame)
	}
}

func TestEncodePingFrameMatchesOfficialSDK(t *testing.T) {
	got := EncodeFrame(NewPingFrame(100))
	if !bytes.Equal(got, goldenPingFrame) {
		t.Fatalf("ping 帧不一致\n got=%v\nwant=%v", got, goldenPingFrame)
	}
}

func TestDecodeFrameGolden(t *testing.T) {
	f, err := DecodeFrame(goldenDataFrame)
	if err != nil {
		t.Fatal(err)
	}
	if f.SeqID != 1234 || f.LogID != 987654321 {
		t.Fatalf("SeqID/LogID 错: %+v", f)
	}
	if f.Service != 100 || f.Method != methodData {
		t.Fatalf("service/method 错: %+v", f)
	}
	if f.Header("type") != "event" || f.Header("message_id") != "om_x1" {
		t.Fatalf("headers 错: %+v", f.Headers)
	}
	if string(f.Payload) != `{"hello":"世界"}` {
		t.Fatalf("payload 错: %q", f.Payload)
	}
	// 往返一致
	if !bytes.Equal(EncodeFrame(f), goldenDataFrame) {
		t.Fatal("解码再编码后字节变了")
	}
}

// 解码必须对未知字段宽容：协议加字段时不能让老版本二进制直接崩。
func TestDecodeFrameSkipsUnknownFields(t *testing.T) {
	var b []byte
	b = appendTagVarint(b, 1, wireVarint, 7)   // SeqID
	b = appendTagVarint(b, 2, wireVarint, 8)   // LogID
	b = appendTagVarint(b, 3, wireVarint, 100) // service
	b = appendTagVarint(b, 4, wireVarint, 1)   // method
	b = appendTagVarint(b, 20, wireVarint, 1)  // 未知 varint 字段
	b = appendTagBytes(b, 21, wireBytes, []byte("future"))
	b = appendTagBytes(b, 8, wireBytes, []byte("payload"))
	f, err := DecodeFrame(b)
	if err != nil {
		t.Fatalf("未知字段应跳过而不是报错: %v", err)
	}
	if f.SeqID != 7 || f.Method != 1 || string(f.Payload) != "payload" {
		t.Fatalf("解析错: %+v", f)
	}
}

func TestDecodeFrameTruncated(t *testing.T) {
	if _, err := DecodeFrame(goldenDataFrame[:len(goldenDataFrame)/2]); err == nil {
		t.Fatal("截断的帧应报错")
	}
	if _, err := DecodeFrame([]byte{}); err != nil {
		t.Fatalf("空帧应解出零值而不是报错: %v", err)
	}
}

// ACK 必须原样回传（SeqID/LogID/service/method/headers 都不变），
// 只换 payload + 追加 biz_rt。改错了飞书会当成没收到，反复重推同一事件。
func TestAckFrameEchoesInboundFrame(t *testing.T) {
	in, err := DecodeFrame(goldenDataFrame)
	if err != nil {
		t.Fatal(err)
	}
	ack := AckFrameFor(in, 42)
	if ack.SeqID != in.SeqID || ack.LogID != in.LogID || ack.Service != in.Service || ack.Method != in.Method {
		t.Fatalf("ACK 改动了入站字段: %+v vs %+v", ack, in)
	}
	for _, h := range in.Headers {
		if ack.Header(h.Key) != h.Value {
			t.Fatalf("ACK 丢了 header %s", h.Key)
		}
	}
	if ack.Header("biz_rt") != "42" {
		t.Fatalf("ACK 未附 biz_rt: %v", ack.Headers)
	}
	if string(ack.Payload) != `{"code":200,"headers":null,"data":null}` {
		t.Fatalf("ACK payload 不是官方字面量: %s", ack.Payload)
	}
}

// ---- 分片重组 ----

func newFrame(mid string, sum, seq int, payload string) *Frame {
	return &Frame{
		Method: methodData,
		Headers: []FrameHeader{{Key: "type", Value: "event"}, {Key: "message_id", Value: mid},
			{Key: "sum", Value: itoaTest(sum)}, {Key: "seq", Value: itoaTest(seq)}},
		Payload: []byte(payload),
	}
}

func itoaTest(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func TestReassemblerSinglePacket(t *testing.T) {
	r := newReassembler()
	payload, ok := r.push(newFrame("m1", 1, 0, "hello"))
	if !ok || string(payload) != "hello" {
		t.Fatalf("sum=1 应直接透传: %q %v", payload, ok)
	}
}

func TestReassemblerMultiPacketOutOfOrder(t *testing.T) {
	r := newReassembler()
	if _, ok := r.push(newFrame("m1", 3, 2, "C")); ok {
		t.Fatal("只到第 3 包不该判定完成")
	}
	if _, ok := r.push(newFrame("m1", 3, 0, "A")); ok {
		t.Fatal("还缺第 2 包不该判定完成")
	}
	payload, ok := r.push(newFrame("m1", 3, 1, "B"))
	if !ok {
		t.Fatal("齐了应判定完成")
	}
	// 乱序到达也要按 seq 顺序拼接
	if string(payload) != "ABC" {
		t.Fatalf("拼接顺序错: %q", payload)
	}
	// 同一 message_id 完成后应被清掉
	if _, ok := r.push(newFrame("m1", 3, 0, "A")); ok {
		t.Fatal("重复包不该当成完整事件")
	}
}

func TestReassemblerDifferentMessagesIndependent(t *testing.T) {
	r := newReassembler()
	r.push(newFrame("m1", 2, 0, "A"))
	payload, ok := r.push(newFrame("m2", 1, 0, "solo"))
	if !ok || string(payload) != "solo" {
		t.Fatalf("不同 message_id 应互不干扰: %q %v", payload, ok)
	}
}

func TestVarintRoundTrip(t *testing.T) {
	for _, v := range []uint64{0, 1, 127, 128, 300, 1 << 20, 1 << 32, ^uint64(0) >> 1} {
		enc := appendVarint(nil, v)
		got, n, err := readVarint(enc)
		if err != nil || n != len(enc) || got != v {
			t.Fatalf("varint 往返失败: %d -> %d (%d bytes, %v)", v, got, n, err)
		}
	}
	if _, _, err := readVarint([]byte{0x80}); err == nil {
		t.Fatal("续位未结束应报错")
	}
}

func TestFrameHeaderSetOverwrite(t *testing.T) {
	f := &Frame{}
	f.SetHeader("biz_rt", "1")
	f.SetHeader("biz_rt", "2")
	if len(f.Headers) != 1 || f.Header("biz_rt") != "2" {
		t.Fatalf("SetHeader 应覆盖: %+v", f.Headers)
	}
}

// ---- 入站解析 ----

const sampleMessageEvent = `{
  "schema":"2.0",
  "header":{"event_id":"ev_1","event_type":"im.message.receive_v1","app_id":"cli_x"},
  "event":{
    "sender":{"sender_id":{"open_id":"ou_alice","user_id":"69"},"sender_type":"user"},
    "message":{
      "message_id":"om_1","chat_id":"oc_g1","chat_type":"group","message_type":"text",
      "content":"{\"text\":\"@_user_1 帮我看看构建为什么失败\"}",
      "mentions":[{"key":"@_user_1","id":{"open_id":"ou_bot"},"name":"bot"}],
      "parent_id":"om_0"
    }
  }
}`

func decodeEvent(t *testing.T, raw string) *feishuEvent {
	t.Helper()
	var ev feishuEvent
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		t.Fatal(err)
	}
	return &ev
}

func TestParseMessageEventStripsMentionAndDetectsBot(t *testing.T) {
	in, ok := parseFeishuMessageEvent(decodeEvent(t, sampleMessageEvent), "ou_bot")
	if !ok {
		t.Fatal("应识别为有效消息")
	}
	if in.Platform != "feishu" || in.ID != "om_1" || in.ChatID != "oc_g1" {
		t.Fatalf("基础字段错: %+v", in)
	}
	if in.ChatType != "group" {
		t.Fatalf("chat_type 错: %s", in.ChatType)
	}
	if in.UserID != "ou_alice" {
		t.Fatalf("user id 应取 open_id: %+v", in)
	}
	if !in.Mentioned {
		t.Fatal("应判定为 @ 了机器人")
	}
	if strings.Contains(in.Text, "@_user_1") {
		t.Fatalf("@ 占位符未清理: %q", in.Text)
	}
	if in.Text != "帮我看看构建为什么失败" {
		t.Fatalf("正文错: %q", in.Text)
	}
	if in.ReplyToMessageID != "om_0" {
		t.Fatalf("应记录被回复的消息: %+v", in)
	}
}

// open_id 未知时退化为「有 mention 就算 @ 我」——宁可多响应，不要漏掉呼叫。
func TestParseMessageEventMentionFallbackWhenBotUnknown(t *testing.T) {
	in, _ := parseFeishuMessageEvent(decodeEvent(t, sampleMessageEvent), "")
	if !in.Mentioned {
		t.Fatal("bot open_id 未知时应退化为有 mention 即算")
	}
}

func TestParseMessageEventIgnoresOtherBotMention(t *testing.T) {
	// 群里 A @ B 说话（没 @ 机器人），机器人不该插话
	raw := strings.Replace(sampleMessageEvent, `"id":{"open_id":"ou_bot"}`, `"id":{"open_id":"ou_charlie"}`, 1)
	in, ok := parseFeishuMessageEvent(decodeEvent(t, raw), "ou_bot")
	if !ok {
		t.Fatal("消息本身有效")
	}
	if in.Mentioned {
		t.Fatal("只 @ 了别人，不该判定 @ 我")
	}
}

func TestParseMessageEventSkipsNonUserSender(t *testing.T) {
	raw := strings.Replace(sampleMessageEvent, `"sender_type":"user"`, `"sender_type":"app"`, 1)
	if _, ok := parseFeishuMessageEvent(decodeEvent(t, raw), "ou_bot"); ok {
		t.Fatal("机器人自己发的消息必须过滤，否则会被自己的回复唤醒")
	}
}

func TestParseMessageEventFileBecomesMedia(t *testing.T) {
	raw := strings.Replace(sampleMessageEvent, `"message_type":"text"`, `"message_type":"file"`, 1)
	raw = strings.Replace(raw, `"content":"{\"text\":\"@_user_1 帮我看看构建为什么失败\"}"`,
		`"content":"{\"file_key\":\"file_v3_abc\",\"file_name\":\"报告.pdf\"}"`, 1)
	in, ok := parseFeishuMessageEvent(decodeEvent(t, raw), "ou_bot")
	if !ok {
		t.Fatal("文件消息应能被识别（附件走 Media，由适配器异步下载）")
	}
	if len(in.Media) != 1 || in.Media[0].Kind != "file" || in.Media[0].Key != "file_v3_abc" || in.Media[0].Name != "报告.pdf" {
		t.Fatalf("文件附件解析不对: %+v", in.Media)
	}
}

func TestParseMessageEventImageBecomesMedia(t *testing.T) {
	raw := strings.Replace(sampleMessageEvent, `"message_type":"text"`, `"message_type":"image"`, 1)
	raw = strings.Replace(raw, `"content":"{\"text\":\"@_user_1 帮我看看构建为什么失败\"}"`,
		`"content":"{\"image_key\":\"img_v3_abc\"}"`, 1)
	in, ok := parseFeishuMessageEvent(decodeEvent(t, raw), "ou_bot")
	if !ok {
		t.Fatal("图片消息应能被识别")
	}
	if len(in.Media) != 1 || in.Media[0].Kind != "image" || in.Media[0].Key != "img_v3_abc" {
		t.Fatalf("图片附件解析不对: %+v", in.Media)
	}
}

func TestParseMessageEventPostRichText(t *testing.T) {
	// 飞书富文本的 content 字段是「一段 JSON 字符串」，其中 content[][] 是行→元素的二维数组。
	// 这里直接用结构体拼，避免手写多层转义（转义本身就是这类解析最容易踩的坑）。
	post := map[string]any{
		"title": "标题",
		"content": []any{
			[]any{map[string]any{"tag": "text", "text": "第一行"}, map[string]any{"tag": "a", "text": "链接"}},
			[]any{map[string]any{"tag": "text", "text": "第二行"}},
		},
	}
	postRaw, err := json.Marshal(post)
	if err != nil {
		t.Fatal(err)
	}
	ev := map[string]any{
		"schema": "2.0",
		"header": map[string]any{"event_id": "ev_p", "event_type": "im.message.receive_v1"},
		"event": map[string]any{
			"sender": map[string]any{
				"sender_id":   map[string]any{"open_id": "ou_alice"},
				"sender_type": "user",
			},
			"message": map[string]any{
				"message_id":   "om_p",
				"chat_id":      "oc_g1",
				"chat_type":    "p2p",
				"message_type": "post",
				"content":      string(postRaw),
			},
		},
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	in, ok := parseFeishuMessageEvent(decodeEvent(t, string(raw)), "ou_bot")
	if !ok {
		t.Fatal("富文本应能解析")
	}
	if !strings.Contains(in.Text, "第一行") || !strings.Contains(in.Text, "第二行") {
		t.Fatalf("富文本正文缺行: %q", in.Text)
	}
	if in.ChatType != "dm" {
		t.Fatalf("p2p 应归为 dm: %s", in.ChatType)
	}
}

func TestServiceIDFrom(t *testing.T) {
	if got := serviceIDFrom("wss://msg.feishu.cn/ws?device_id=abc&service_id=100"); got != 100 {
		t.Fatalf("service_id 解析错: %d", got)
	}
	if got := serviceIDFrom("wss://x/ws"); got != 0 {
		t.Fatalf("缺 service_id 应为 0: %d", got)
	}
}

// 一键授权链接：用户在浏览器点一次确认即可批量开通权限（即时生效，无需发版）。
// 链接打不开/格式错，用户就得回控制台逐项勾选——这是「扫码后还要手动设置」的主要残留。
func TestAuthLinkFormat(t *testing.T) {
	got := AuthLink("cli_abc", "feishu", nil)
	want := "https://open.feishu.cn/app/cli_abc/auth?q=" +
		"im:message,im:message:send_as_bot,im:message.group_at_msg,im:chat:readonly" +
		"&op_from=openapi&token_type=tenant"
	if got != want {
		t.Fatalf("授权链接格式错:\n got=%s\nwant=%s", got, want)
	}
	// 国际版换域名
	if !strings.HasPrefix(AuthLink("cli_x", "lark", nil), "https://open.larksuite.com/app/cli_x/auth?") {
		t.Fatalf("lark 域名应换: %s", AuthLink("cli_x", "lark", nil))
	}
	// 域名大小写/空白容错
	if !strings.HasPrefix(AuthLink("cli_x", " LARK ", nil), "https://open.larksuite.com/") {
		t.Fatalf("域名容错: %s", AuthLink("cli_x", " LARK ", nil))
	}
	// 显式传 scope 优先
	if got := AuthLink("cli_x", "feishu", []string{"im:message"}); !strings.Contains(got, "q=im:message&") {
		t.Fatalf("显式 scope 应优先: %s", got)
	}
}

// 长连接失败的错误提示：用户看到 "code=514 msg=AuthFailed" 完全不知道该做什么。
// 提示必须指向可执行的下一步（改订阅方式 / 停掉多余连接 / 检查凭据与域名）。
func TestWSHintActionable(t *testing.T) {
	if WSHint(nil) != "" {
		t.Fatal("没有错误就不该有提示")
	}
	// 订阅方式不是长连接时的典型报错
	h := WSHint(wsErr("获取长连接地址失败: code=514 msg=AuthFailed"))
	if !strings.Contains(h, "使用长连接接收事件") || !strings.Contains(h, "open.feishu.cn/app") {
		t.Fatalf("514 应指向「改订阅方式」: %s", h)
	}
	// 连接数超限
	if h := WSHint(wsErr("code=1000040350")); !strings.Contains(h, "50") {
		t.Fatalf("超限提示不对: %s", h)
	}
	// 凭据不对
	if h := WSHint(wsErr("code=1000040344 NoCredential")); !strings.Contains(h, "app_id") {
		t.Fatalf("凭据提示不对: %s", h)
	}
	// 认不出来的错误不乱给建议
	if h := WSHint(wsErr("dial tcp: i/o timeout")); h != "" {
		t.Fatalf("未知错误不该瞎猜: %s", h)
	}
}

type wsErr string

func (e wsErr) Error() string { return string(e) }
