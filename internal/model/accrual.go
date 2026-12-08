package model

type AccrualStatus string

const (
	// AccrualRegistered means the order awaits calculation.
	AccrualRegistered AccrualStatus = "REGISTERED"
	// AccrualProcessing means calculation is in progress.
	AccrualProcessing AccrualStatus = "PROCESSING"
	// AccrualInvalid is a final rejection.
	AccrualInvalid AccrualStatus = "INVALID"
	// AccrualProcessed is a final calculation.
	AccrualProcessed AccrualStatus = "PROCESSED"
)

type AccrualResult struct {
	Number  string
	Status  AccrualStatus
	Accrual int64
}
