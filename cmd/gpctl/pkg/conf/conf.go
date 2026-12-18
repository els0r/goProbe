package conf

const (
	serverKey = "server"

	GoProbeServerAddr    = serverKey + ".addr"     // GoProbeServerAddr : The server endpoint / address of form <host>:<port>
	GoProbeServerKeyFile = serverKey + ".key-file" // GoProbeServerKeyFile : File holding the API key presented to the server
	RequestTimeout       = "timeout"               // RequestTimeout : The request timeout
)
