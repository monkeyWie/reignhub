package server

import "github.com/monkeyWie/qent/punch"

type UDPProbe = punch.STUNServer
type TCPProbe = punch.TCPSTUNServer

func ListenSTUN(address string) (*UDPProbe, error)    { return punch.ListenSTUN(address) }
func ListenTCPSTUN(address string) (*TCPProbe, error) { return punch.ListenTCPSTUN(address) }
