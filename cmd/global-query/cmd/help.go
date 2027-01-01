package cmd

const (
	supportedCmds = "{server|migrate-querier-config}"
	helpBase      = `
  global-query ` + supportedCmds + `

  Query server for running distributed goQuery queries and aggregating the results.
`
)
