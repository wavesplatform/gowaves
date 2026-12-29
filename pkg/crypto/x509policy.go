package crypto

import (
	"errors"
	"maps"
)

// This file holds a port of Java's PolicyChecker (sun.security.provider.certpath) for
// validateCertificateChainOffline.

// policyNode stands for all nodes with the same valid policy at the deepest level of the valid policy tree of
// RFC 5280, 6.1.2.
type policyNode struct {
	expected         map[string]struct{}
	originalExpected bool // The expected policies were not set by a mapping.
}

func newPolicyNode(expected string, byMapping bool) *policyNode {
	return &policyNode{expected: map[string]struct{}{expected: {}}, originalExpected: !byMapping}
}

func (n *policyNode) addExpected(policy string) {
	if n.originalExpected {
		clear(n.expected)
		n.originalExpected = false
	}
	n.expected[policy] = struct{}{}
}

// policyLevel is the deepest level of the valid policy tree by the valid policies of its nodes. An empty level is
// an empty tree.
//
// Java keeps the whole tree, where a policy can have a node under every parent, so policy mappings of a few
// certificates multiply the nodes. The nodes of one level with the same valid policy never differ: they are made
// with the same expected policies, and a mapping changes or deletes all of them. The levels above only matter by
// whether they have descendants at the deepest level, so one node for a policy gives the same result, and the size
// of a level is bounded by the sizes of the extensions.
type policyLevel map[string]*policyNode

// expectedPolicies returns the union of the expected policy sets of the level's nodes.
func (l policyLevel) expectedPolicies() map[string]struct{} {
	expected := make(map[string]struct{})
	for _, node := range l {
		maps.Copy(expected, node.expected)
	}
	return expected
}

// javaPolicyChecker is a port of Java's PolicyChecker with the default PKIXParameters: the initial policy set
// is anyPolicy, nothing is inhibited and policy qualifiers in critical policies are rejected. With anyPolicy as
// the initial set, the tree matters only by whether it is empty.
type javaPolicyChecker struct {
	level            policyLevel
	explicitPolicy   int
	policyMapping    int
	inhibitAnyPolicy int
}

func newJavaPolicyChecker(pathLen int) *javaPolicyChecker {
	return &javaPolicyChecker{
		level:            policyLevel{anyPolicyOID: newPolicyNode(anyPolicyOID, false)},
		explicitPolicy:   pathLen + 1,
		policyMapping:    pathLen + 1,
		inhibitAnyPolicy: pathLen + 1,
	}
}

func (c *javaPolicyChecker) check(ext javaPathExtensions, selfIssued, final bool) error {
	level, err := c.processPolicies(ext, selfIssued, final)
	if err != nil {
		return err
	}
	c.level = level
	if !final {
		c.explicitPolicy = mergeJavaExplicitPolicy(c.explicitPolicy, ext, selfIssued, false)
		c.policyMapping = mergeJavaPolicyMapping(c.policyMapping, ext, selfIssued)
		c.inhibitAnyPolicy = mergeJavaInhibitAnyPolicy(c.inhibitAnyPolicy, ext, selfIssued)
	}
	return nil
}

func mergeJavaExplicitPolicy(explicitPolicy int, ext javaPathExtensions, selfIssued, final bool) int {
	if explicitPolicy > 0 && !selfIssued {
		explicitPolicy--
	}
	require := ext.requireExplicit
	if !final {
		if require != -1 && (explicitPolicy == -1 || require < explicitPolicy) {
			explicitPolicy = require
		}
	} else if require == 0 {
		explicitPolicy = require
	}
	return explicitPolicy
}

func mergeJavaPolicyMapping(policyMapping int, ext javaPathExtensions, selfIssued bool) int {
	if policyMapping > 0 && !selfIssued {
		policyMapping--
	}
	inhibit := ext.inhibitMapping
	if inhibit != -1 && (policyMapping == -1 || inhibit < policyMapping) {
		policyMapping = inhibit
	}
	return policyMapping
}

func mergeJavaInhibitAnyPolicy(inhibitAnyPolicy int, ext javaPathExtensions, selfIssued bool) int {
	if inhibitAnyPolicy > 0 && !selfIssued {
		inhibitAnyPolicy--
	}
	if skip := ext.skipCerts; skip != -1 && skip < inhibitAnyPolicy {
		inhibitAnyPolicy = skip
	}
	return inhibitAnyPolicy
}

// processPolicies implements PolicyChecker.processPolicies, RFC 5280 6.1.3 (d) to (f) and 6.1.4 (a) and (b).
func (c *javaPolicyChecker) processPolicies(ext javaPathExtensions, selfIssued, final bool) (policyLevel, error) {
	var level policyLevel
	if ext.policies != nil && len(c.level) != 0 {
		var err error
		if level, err = c.processCertificatePolicies(ext.policies, selfIssued, final); err != nil {
			return nil, err
		}
	}
	if len(level) != 0 && !final {
		if err := c.processPolicyMappings(ext, level); err != nil {
			return nil, err
		}
	}
	explicitPolicy := c.explicitPolicy
	if final {
		explicitPolicy = mergeJavaExplicitPolicy(explicitPolicy, ext, selfIssued, true)
	}
	if explicitPolicy == 0 && len(level) == 0 {
		return nil, errors.New("non-null policy tree required and policy tree is null")
	}
	return level, nil
}

// processCertificatePolicies returns the next level of the tree for the certificate's policies (RFC 5280
// 6.1.3 (d)). Policy qualifiers of a critical extension are rejected, as the default PKIXParameters request.
func (c *javaPolicyChecker) processCertificatePolicies(
	policies *javaCertificatePolicies, selfIssued, final bool,
) (policyLevel, error) {
	expected := c.level.expectedPolicies()
	_, anyExpected := expected[anyPolicyOID]
	next := make(policyLevel)
	foundAnyPolicy := false
	for _, p := range policies.policies {
		if p.oid == anyPolicyOID {
			foundAnyPolicy = true
			continue
		}
		if p.hasQualifiers && policies.critical {
			return nil, errors.New("critical policy qualifiers present in certificate")
		}
		if _, ok := expected[p.oid]; ok || anyExpected {
			next[p.oid] = newPolicyNode(p.oid, false)
		}
	}
	if foundAnyPolicy && (c.inhibitAnyPolicy > 0 || (!final && selfIssued)) {
		for policy := range expected {
			next[policy] = newPolicyNode(policy, false)
		}
	}
	return next, nil
}

// processPolicyMappings applies the certificate's policy mappings to the level (RFC 5280 6.1.4 (a) and (b)).
func (c *javaPolicyChecker) processPolicyMappings(ext javaPathExtensions, level policyLevel) error {
	for _, m := range ext.mappings {
		if m.issuerDomain == anyPolicyOID {
			return errors.New("encountered an issuerDomainPolicy of ANY_POLICY")
		}
		if m.subjectDomain == anyPolicyOID {
			return errors.New("encountered a subjectDomainPolicy of ANY_POLICY")
		}
		c.applyPolicyMapping(level, m)
	}
	return nil
}

// applyPolicyMapping maps the node of the issuer domain policy, or deletes it if mapping is inhibited.
func (c *javaPolicyChecker) applyPolicyMapping(level policyLevel, m javaPolicyMapping) {
	mappingAllowed := c.policyMapping > 0 || c.policyMapping == -1
	node, ok := level[m.issuerDomain]
	switch {
	case ok && mappingAllowed:
		node.addExpected(m.subjectDomain)
	case ok:
		delete(level, m.issuerDomain)
	case mappingAllowed && level[anyPolicyOID] != nil:
		level[m.issuerDomain] = newPolicyNode(m.subjectDomain, true)
	}
}
