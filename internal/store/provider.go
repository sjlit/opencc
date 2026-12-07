package store

import "context"

type DeviceRecord struct {
	ID          uint64
	Domain      string
	Extension   string
	DisplayName string
	Password    string
	CallTimeout int
	Contact     string
	Status      string
	Enabled     bool
}

type QueueRecord struct {
	ID           uint64
	Domain       string
	Name         string
	Strategy     string
	Sound        string
	RingTimeout  int
	RingInterval int
	MaxWait      int
	Enabled      bool
}

type QueueMember struct {
	ID      uint64
	QueueID uint64
	Device  string
	Weight  int
	Enabled bool
}

type IVRRecord struct {
	ID      uint64
	Domain  string
	Name    string
	Data    string
	Version int
	Enabled bool
}

// Provider 是阶段 4 动态配置的读取接口；阶段 2/3 可以由静态实现提供。
type Provider interface {
	Device(ctx context.Context, domain, extension string) (*DeviceRecord, error)
	Queue(ctx context.Context, domain, name string) (*QueueRecord, []*QueueMember, error)
	IVR(ctx context.Context, domain, name string) (*IVRRecord, error)
}
