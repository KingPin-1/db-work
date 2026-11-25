package ejson

import "go.mongodb.org/mongo-driver/v2/bson"

// ParseDecimal parses a $numberDecimal string; inexact values are refused, as js-bson's fromString does.
func ParseDecimal(s string) (bson.Decimal128, error) { return bson.ParseDecimal128(s) }

// DecimalString formats a Decimal128 with the decimal specification's to-scientific-string rules.
func DecimalString(d bson.Decimal128) string { return d.String() }
