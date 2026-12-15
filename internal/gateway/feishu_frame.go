package gateway

// 飞书长连接（WebSocket）帧编解码。
//
// 协议要点（与官方 Go/Python SDK 的 ws 包逐字段对齐，也有一份第三方 Rust 独立实现佐证）：
//   - WS 上只走 **binary** 消息，内容是 proto2 定义的 pbbp2.Frame；
//   - Frame.method: 0 = control（ping/pong），1 = data（event/card）；具体类型看 header "type"；
//   - 握手：POST {base}/callback/ws/endpoint，body 带 AppID/AppSecret（**没有** Authorization 头），
//     返回的 URL 里带 device_id 与 service_id；service_id 之后要回填到每帧的 service 字段；
//   - 连上后不发注册帧，直接起收包循环 + ping 循环（首个 ping 立刻发）；
//   - 收到 data 帧必须在 3 秒内 ACK：**把入站帧原样回传**（SeqID/LogID/service/method 都不变），
//     只把 payload 换成 {"code":200,"headers":null,"data":null} 并追加 header biz_rt；
//   - 大事件会拆包：header sum/seq/message_id，sum>1 时按 seq 拼接；
//   - pong 的 payload 可能带新的 ClientConfig（服务端可中途改心跳间隔），必须解析。
//
// 为什么手写 protobuf：项目约束是零依赖单二进制，为此引入 google.golang.org/protobuf
// 不划算——这里只需要 4 个 varint 字段 + 1 个嵌套 message + 1 个 bytes 字段，
// 手写约 150 行，且解码对未知字段宽容跳过（协议加字段不会崩）。

import (
	"errors"
	"fmt"
)

// Frame 对应 pbbp2.Frame（proto2）。
type Frame struct {
	SeqID    uint64
	LogID    uint64
	Service  int32
	Method   int32
	Headers  []FrameHeader
	Encoding string // payload_encoding（字段 6，当前协议未使用，保留透传）
	Payload  []byte // 字段 8
}

// FrameHeader Frame.headers 的一项。
type FrameHeader struct {
	Key   string
	Value string
}

// Header 取 header 值（不存在返回空串）。
func (f *Frame) Header(key string) string {
	for _, h := range f.Headers {
		if h.Key == key {
			return h.Value
		}
	}
	return ""
}

// SetHeader 写入/覆盖一个 header。
func (f *Frame) SetHeader(key, value string) {
	for i := range f.Headers {
		if f.Headers[i].Key == key {
			f.Headers[i].Value = value
			return
		}
	}
	f.Headers = append(f.Headers, FrameHeader{Key: key, Value: value})
}

// frame 字段号（proto2 tag）。
const (
	fieldSeqID     = 1
	fieldLogID     = 2
	fieldService   = 3
	fieldMethod    = 4
	fieldHeaders   = 5
	fieldEncoding  = 6
	fieldPayload   = 8
	fieldHeaderKey = 1
	fieldHeaderVal = 2
)

// 方法枚举。
const (
	methodControl = 0
	methodData    = 1
)

// EncodeFrame 序列化 Frame。
func EncodeFrame(f *Frame) []byte {
	var b []byte
	b = appendTagVarint(b, fieldSeqID, wireVarint, f.SeqID)
	b = appendTagVarint(b, fieldLogID, wireVarint, f.LogID)
	b = appendTagVarint(b, fieldService, wireVarint, uint64(f.Service))
	b = appendTagVarint(b, fieldMethod, wireVarint, uint64(f.Method))
	for _, h := range f.Headers {
		var inner []byte
		inner = appendTagBytes(inner, fieldHeaderKey, wireBytes, []byte(h.Key))
		inner = appendTagBytes(inner, fieldHeaderVal, wireBytes, []byte(h.Value))
		b = appendTagBytes(b, fieldHeaders, wireBytes, inner)
	}
	if f.Encoding != "" {
		b = appendTagBytes(b, fieldEncoding, wireBytes, []byte(f.Encoding))
	}
	if len(f.Payload) > 0 {
		b = appendTagBytes(b, fieldPayload, wireBytes, f.Payload)
	}
	return b
}

// DecodeFrame 反序列化 Frame；未知字段/未知 wire type 一律跳过。
func DecodeFrame(data []byte) (*Frame, error) {
	f := &Frame{}
	pos := 0
	for pos < len(data) {
		tag, n, err := readVarint(data[pos:])
		if err != nil {
			return nil, fmt.Errorf("frame tag: %w", err)
		}
		pos += n
		field, wire := tag>>3, tag&7
		switch wire {
		case wireVarint:
			v, n, err := readVarint(data[pos:])
			if err != nil {
				return nil, fmt.Errorf("frame field %d: %w", field, err)
			}
			pos += n
			switch field {
			case fieldSeqID:
				f.SeqID = v
			case fieldLogID:
				f.LogID = v
			case fieldService:
				f.Service = int32(v)
			case fieldMethod:
				f.Method = int32(v)
			}
		case wireBytes:
			l, n, err := readVarint(data[pos:])
			if err != nil {
				return nil, fmt.Errorf("frame field %d len: %w", field, err)
			}
			pos += n
			if uint64(len(data)-pos) < l {
				return nil, errors.New("frame: length-delimited field truncated")
			}
			raw := data[pos : pos+int(l)]
			pos += int(l)
			switch field {
			case fieldHeaders:
				h, err := decodeHeader(raw)
				if err != nil {
					return nil, err
				}
				f.Headers = append(f.Headers, h)
			case fieldEncoding:
				f.Encoding = string(raw)
			case fieldPayload:
				// 复制一份：WS 读缓冲会被复用，直接引用会在下一帧到来时被覆盖。
				f.Payload = append([]byte(nil), raw...)
			}
		case wireFixed64:
			if len(data)-pos < 8 {
				return nil, errors.New("frame: fixed64 truncated")
			}
			pos += 8
		case wireFixed32:
			if len(data)-pos < 4 {
				return nil, errors.New("frame: fixed32 truncated")
			}
			pos += 4
		default:
			return nil, fmt.Errorf("frame: unsupported wire type %d", wire)
		}
	}
	return f, nil
}

func decodeHeader(raw []byte) (FrameHeader, error) {
	var h FrameHeader
	pos := 0
	for pos < len(raw) {
		tag, n, err := readVarint(raw[pos:])
		if err != nil {
			return h, errors.New("header tag")
		}
		pos += n
		field, wire := tag>>3, tag&7
		if wire != wireBytes {
			return h, errors.New("header: unexpected wire type")
		}
		l, n, err := readVarint(raw[pos:])
		if err != nil {
			return h, errors.New("header len")
		}
		pos += n
		if uint64(len(raw)-pos) < l {
			return h, errors.New("header truncated")
		}
		v := string(raw[pos : pos+int(l)])
		pos += int(l)
		switch field {
		case fieldHeaderKey:
			h.Key = v
		case fieldHeaderVal:
			h.Value = v
		}
	}
	return h, nil
}

// wire type。
const (
	wireVarint  = 0
	wireFixed64 = 1
	wireBytes   = 2
	wireFixed32 = 5
)

func appendVarint(b []byte, v uint64) []byte {
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

func appendTagVarint(b []byte, field, wire uint64, v uint64) []byte {
	b = appendVarint(b, field<<3|wire)
	return appendVarint(b, v)
}

func appendTagBytes(b []byte, field, wire uint64, v []byte) []byte {
	b = appendVarint(b, field<<3|wire)
	b = appendVarint(b, uint64(len(v)))
	return append(b, v...)
}

// readVarint 解一个 LEB128 varint，返回值与消耗字节数。
func readVarint(b []byte) (uint64, int, error) {
	var v uint64
	var shift uint
	for i := 0; i < len(b); i++ {
		c := b[i]
		v |= uint64(c&0x7f) << shift
		if c&0x80 == 0 {
			return v, i + 1, nil
		}
		shift += 7
		if shift >= 64 {
			return 0, 0, errors.New("varint overflow")
		}
	}
	return 0, 0, errShortBuf
}

// errShortBuf 数据不够读完一个 varint。
var errShortBuf = errors.New("unexpected end of buffer")

// NewPingFrame 客户端心跳帧（SeqID/LogID 置 0，与官方 SDK 一致）。
func NewPingFrame(serviceID int32) *Frame {
	return &Frame{
		SeqID:   0,
		LogID:   0,
		Service: serviceID,
		Method:  methodControl,
		Headers: []FrameHeader{{Key: "type", Value: "ping"}},
	}
}

// AckFrameFor 构造入站帧的 ACK：原帧回传，只换 payload + 追加 biz_rt。
// 官方 SDK 的 ACK 体固定是这个字面量（headers/data 显式为 null），不要自作主张改。
func AckFrameFor(in *Frame, bizRtMS int) *Frame {
	out := &Frame{
		SeqID:    in.SeqID,
		LogID:    in.LogID,
		Service:  in.Service,
		Method:   in.Method,
		Encoding: in.Encoding,
		Payload:  []byte(`{"code":200,"headers":null,"data":null}`),
	}
	out.Headers = append(out.Headers, in.Headers...)
	out.SetHeader("biz_rt", fmt.Sprintf("%d", bizRtMS))
	return out
}
