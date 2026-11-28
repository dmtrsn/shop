package memory

import (
	"sweetshop/internal/domain"
	"sweetshop/tests/contract"
	"testing"
)

func TestProductPublicationParity(t *testing.T) {
	s := NewDemo()
	contract.RunProductPublication(t, s, func(p domain.Product) { s.mu.Lock(); defer s.mu.Unlock(); s.products[p.ID] = p })
}
