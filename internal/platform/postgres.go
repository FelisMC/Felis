package platform

const (
	PostgresName            = "felis-postgres"
	PostgresContainer       = "postgres"
	PostgresPort      int32 = 5432
	PostgresSocketDir       = "/var/run/postgresql"
)

// Database labels omit part-of=felis-control-plane to exclude it from control-plane network peers.
func postgresLabels() map[string]string {
	return map[string]string{
		LabelName:      appName,
		LabelComponent: ComponentPostgres,
	}
}
