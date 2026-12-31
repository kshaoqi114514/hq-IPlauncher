package p2p

import (
	"encoding/binary"
	"errors"
	"hqip/internal/netx"
	"math"
	"net"
	"sync"
	"time"
)

type udpPeer struct {
	conn *net.UDPConn
	last int64
}

// serveTunnelUDP 在共享端把加密数据报转发到本机 UDP 服务。
func serveTunnelUDP(dg datagramIO, target string, enabled bool, logf func(string, ...any)) {
	if dg == nil || !enabled {
		return
	}
	// 目标地址固定不变，提前解析：解析失败说明隧道目标配置有误，记录后直接退出循环。
	raddr, err := net.ResolveUDPAddr("udp", target)
	if err != nil {
		if logf != nil {
			logf("共享端 UDP 转发目标地址不合法 %s：%v", target, err)
		}
		return
	}
	var mu sync.Mutex
	peers := make(map[uint32]*udpPeer)
	defer func() {
		mu.Lock()
		for _, p := range peers {
			_ = p.conn.Close()
		}
		peers = map[uint32]*udpPeer{}
		mu.Unlock()
	}()
	for {
		pkt, err := dg.Recv(800 * time.Millisecond)
		if err != nil {
			if errors.Is(err, errDgramTimeout) {
				continue
			}
			return
		}
		if len(pkt) < 5 {
			continue
		}
		id := binary.BigEndian.Uint32(pkt[:4])
		payload := pkt[4:]
		mu.Lock()
		p := peers[id]
		if p == nil {
			if len(peers) >= maxVisitorUDP {
				// 访客数达到上限：淘汰最久未活跃的一条（并关闭其上报套接字），
				// 不能直接丢弃新访客的数据报。
				var oldID uint32
				oldest := int64(math.MaxInt64)
				for pid, pp := range peers {
					if pp.last < oldest {
						oldest = pp.last
						oldID = pid
					}
				}
				if op := peers[oldID]; op != nil {
					delete(peers, oldID)
					_ = op.conn.Close()
				}
			}
			conn, err := net.DialUDP("udp", nil, raddr)
			if err != nil {
				if logf != nil {
					logf("共享端无法连接本机 UDP 服务 %s：%v", target, err)
				}
				mu.Unlock()
				continue
			}
			p = &udpPeer{conn: conn, last: time.Now().Unix()}
			peers[id] = p
			go func(id uint32, p *udpPeer) {
				buf := make([]byte, 65535)
				for {
					_ = p.conn.SetReadDeadline(time.Now().Add(60 * time.Second))
					n, err := p.conn.Read(buf)
					if err != nil {
						break
					}
					out := make([]byte, 4+n)
					binary.BigEndian.PutUint32(out, id)
					copy(out[4:], buf[:n])
					if err := dg.Send(out); err != nil {
						break
					}
				}
				mu.Lock()
				delete(peers, id)
				mu.Unlock()
				_ = p.conn.Close()
			}(id, p)
		}
		p.last = time.Now().Unix()
		mu.Unlock()
		if _, err := p.conn.Write(payload); err != nil {
			logConnIssue(logf, "共享端 UDP 转发（共享端→本机 "+target+"）异常", err)
		}
	}
}

// visitorUDP 在访问端维护「访客来源地址 ↔ 会话 ID」映射并双向转发。
type visitorUDP struct {
	conn  *net.UDPConn
	dg    datagramIO
	logf  func(string, ...any)
	table *netx.VisitorTable
}

func newVisitorUDP(conn *net.UDPConn, dg datagramIO, logf func(string, ...any)) *visitorUDP {
	v := &visitorUDP{
		conn:  conn,
		dg:    dg,
		logf:  logf,
		table: netx.NewVisitorTable(maxVisitorUDP),
	}
	go v.readLocal()
	go v.readRemote()
	return v
}

func (v *visitorUDP) readLocal() {
	buf := make([]byte, 65535)
	for {
		n, src, err := v.conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		// 满额时由 VisitorTable 按最近活跃时间淘汰最旧映射；被淘汰访客再次发包会重新建表。
		id := v.table.ID(src)
		out := make([]byte, 4+n)
		binary.BigEndian.PutUint32(out, id)
		copy(out[4:], buf[:n])
		if err := v.dg.Send(out); err != nil {
			logConnIssue(v.logf, "访问端 UDP 转发（访客→共享端）异常", err)
		}
	}
}

func (v *visitorUDP) readRemote() {
	for {
		pkt, err := v.dg.Recv(800 * time.Millisecond)
		if err != nil {
			if errors.Is(err, errDgramTimeout) {
				continue
			}
			return
		}
		if len(pkt) < 5 {
			continue
		}
		id := binary.BigEndian.Uint32(pkt[:4])
		addr := v.table.Addr(id)
		if addr == nil {
			continue
		}
		if _, err := v.conn.WriteToUDP(pkt[4:], addr); err != nil {
			logConnIssue(v.logf, "访问端 UDP 转发（共享端→访客）异常", err)
		}
	}
}
