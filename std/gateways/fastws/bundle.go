package fastws

import (
	"context"
	"time"

	"github.com/clubpay/ronykit/kit"
	"github.com/clubpay/ronykit/kit/common"
	"github.com/clubpay/ronykit/kit/errors"
	"github.com/clubpay/ronykit/x/rkit"

	"github.com/gobwas/ws"
	"github.com/panjf2000/gnet/v2"
)

const (
	queryPredicate = "fastws.predicate"
)

var noExecuteArg = kit.ExecuteArg{}

type bundle struct {
	listen             string
	l                  kit.Logger
	eh                 gnet.EventHandler
	d                  kit.GatewayDelegate
	cancelOnDisconnect bool

	predicateKey  string
	routes        map[string]*routeData
	rpcInFactory  kit.IncomingRPCFactory
	rpcOutFactory kit.OutgoingRPCFactory
	writeMode     ws.OpCode
}

var _ kit.Gateway = (*bundle)(nil)

func New(opts ...Option) (kit.Gateway, error) {
	b := &bundle{
		routes:        map[string]*routeData{},
		predicateKey:  "predicate",
		rpcInFactory:  common.SimpleIncomingJSONRPC,
		rpcOutFactory: common.SimpleOutgoingJSONRPC,
		l:             common.NewNopLogger(),
		writeMode:     ws.OpText,
	}
	b.eh = newGateway(b)

	for _, opt := range opts {
		opt(b)
	}

	return b, nil
}

func MustNew(opts ...Option) kit.Gateway {
	return rkit.Must(New(opts...))
}

func (b *bundle) Register(
	svcName, contractID string, _ kit.Encoding, sel kit.RouteSelector, input, _ kit.Message,
) {
	rpcSelector, ok := sel.(kit.RPCRouteSelector)
	if !ok {
		return
	}

	b.routes[rpcSelector.GetPredicate()] = &routeData{
		ServiceName: svcName,
		ContractID:  contractID,
		Predicate:   rpcSelector.GetPredicate(),
		Factory:     kit.CreateMessageFactory(input),
	}
}

func (b *bundle) Dispatch(ctx *kit.Context, in []byte) (kit.ExecuteArg, error) {
	if b.cancelOnDisconnect {
		if err := ctx.CancelWhenClientLeaves(); err != nil {
			return noExecuteArg, err
		}
	}

	if len(in) == 0 {
		return noExecuteArg, kit.ErrDecodeIncomingContainerFailed
	}

	inputMsgContainer := b.rpcInFactory()

	err := inputMsgContainer.Unmarshal(in)
	if err != nil {
		return noExecuteArg, errors.Wrap(kit.ErrDecodeIncomingMessageFailed, err)
	}

	routeData := b.routes[inputMsgContainer.GetHdr(b.predicateKey)]
	if routeData == nil {
		return noExecuteArg, kit.ErrNoHandler
	}

	msg := routeData.Factory()
	switch v := msg.(type) {
	case kit.RawMessage:
		err = inputMsgContainer.ExtractMessage(&v)
		msg = v
	default:
		err = inputMsgContainer.ExtractMessage(msg)
	}

	if err != nil {
		return noExecuteArg, errors.Wrap(kit.ErrDecodeIncomingMessageFailed, err)
	}

	ctx.In().
		SetID(inputMsgContainer.GetID()).
		SetHdrMap(inputMsgContainer.GetHdrMap()).
		SetMsg(msg)

	// release the container
	inputMsgContainer.Release()

	return kit.ExecuteArg{
		ServiceName: routeData.ServiceName,
		ContractID:  routeData.ContractID,
		Route:       routeData.Predicate,
	}, nil
}

func (b *bundle) Start(_ context.Context, cfg kit.GatewayStartConfig) error {
	go func() {
		opts := []gnet.Option{
			gnet.WithMulticore(true),
			gnet.WithReusePort(cfg.ReusePort),
			gnet.WithReuseAddr(cfg.ReusePort),
		}

		rkit.Assert(gnet.Run(b.eh, b.listen, opts...))
	}()

	return nil
}

func (b *bundle) Shutdown(ctx context.Context) error {
	ctx, cf := context.WithTimeout(ctx, time.Minute)
	defer cf()

	err := gnet.Stop(ctx, b.listen) //nolint:staticcheck
	if err != nil {
		return err
	}

	return nil
}

func (b *bundle) Subscribe(d kit.GatewayDelegate) {
	b.d = d
}
