package crypto

import (
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"errors"
	"math/rand/v2" // nosemgrep: go.lang.security.audit.crypto.math_random.math-random-used
	"slices"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

// treeNode is a node of the valid policy tree of RFC 5280, 6.1.2, as Java's PolicyNodeImpl keeps it.
type treeNode struct {
	parent           *treeNode
	children         []*treeNode
	validPolicy      string
	expected         []string
	originalExpected bool
	depth            int
}

func newTreeNode(parent *treeNode, validPolicy string, expected string, byMapping bool) *treeNode {
	n := &treeNode{
		parent:           parent,
		validPolicy:      validPolicy,
		expected:         []string{expected},
		originalExpected: !byMapping,
	}
	if parent != nil {
		n.depth = parent.depth + 1
		parent.children = append(parent.children, n)
	}
	return n
}

func (n *treeNode) hasExpected(policy string) bool {
	return slices.Contains(n.expected, policy)
}

func (n *treeNode) addExpected(policy string) {
	if n.originalExpected {
		n.expected = nil
		n.originalExpected = false
	}
	if !n.hasExpected(policy) {
		n.expected = append(n.expected, policy)
	}
}

func (n *treeNode) deleteChild(child *treeNode) {
	for i, c := range n.children {
		if c == child {
			n.children = append(n.children[:i], n.children[i+1:]...)
			return
		}
	}
}

func (n *treeNode) prune(depth int) {
	kept := n.children[:0]
	for _, c := range n.children {
		c.prune(depth)
		if len(c.children) != 0 || depth <= n.depth+1 {
			kept = append(kept, c)
		}
	}
	n.children = kept
}

// nodes returns the nodes at the given depth for which the predicate holds.
func (n *treeNode) nodes(depth int, match func(*treeNode) bool) []*treeNode {
	if n.depth >= depth {
		if match(n) {
			return []*treeNode{n}
		}
		return nil
	}
	var r []*treeNode
	for _, c := range n.children {
		r = append(r, c.nodes(depth, match)...)
	}
	return r
}

func (n *treeNode) nodesExpected(depth int, policy string, matchAny bool) []*treeNode {
	switch {
	case policy == anyPolicyOID:
		return n.nodes(depth, func(*treeNode) bool { return true })
	case matchAny:
		return n.nodes(depth, func(c *treeNode) bool { return c.hasExpected(anyPolicyOID) })
	default:
		return n.nodes(depth, func(c *treeNode) bool { return c.hasExpected(policy) })
	}
}

func (n *treeNode) nodesValid(depth int, policy string) []*treeNode {
	return n.nodes(depth, func(c *treeNode) bool { return c.validPolicy == policy })
}

// treePolicyChecker is a literal port of Java's PolicyChecker, the reference for javaPolicyChecker, with the default
// PKIXParameters: the initial policy set is anyPolicy, nothing is inhibited and policy qualifiers in critical
// policies are rejected.
type treePolicyChecker struct {
	root             *treeNode
	certIndex        int
	explicitPolicy   int
	policyMapping    int
	inhibitAnyPolicy int
}

func newTreePolicyChecker(pathLen int) *treePolicyChecker {
	return &treePolicyChecker{
		root:             newTreeNode(nil, anyPolicyOID, anyPolicyOID, false),
		certIndex:        1,
		explicitPolicy:   pathLen + 1,
		policyMapping:    pathLen + 1,
		inhibitAnyPolicy: pathLen + 1,
	}
}

func (c *treePolicyChecker) check(ext javaPathExtensions, selfIssued, final bool) error {
	root, err := c.processPolicies(ext, selfIssued, final)
	if err != nil {
		return err
	}
	c.root = root
	if !final {
		c.explicitPolicy = mergeJavaExplicitPolicy(c.explicitPolicy, ext, selfIssued, false)
		c.policyMapping = mergeJavaPolicyMapping(c.policyMapping, ext, selfIssued)
		c.inhibitAnyPolicy = mergeJavaInhibitAnyPolicy(c.inhibitAnyPolicy, ext, selfIssued)
	}
	c.certIndex++
	return nil
}

// processPolicies implements PolicyChecker.processPolicies, RFC 5280 6.1.3 (d) to (f) and 6.1.4 (a) and (b).
func (c *treePolicyChecker) processPolicies(ext javaPathExtensions, selfIssued, final bool) (*treeNode, error) {
	root := c.root
	switch {
	case ext.policies != nil && root != nil:
		nonEmpty, err := c.processCertificatePolicies(root, ext.policies, selfIssued, final)
		if err != nil {
			return nil, err
		}
		if !nonEmpty {
			root = nil
		}
	case ext.policies == nil:
		root = nil
	}
	if root != nil && !final {
		nonEmpty, err := c.processPolicyMappings(ext, root)
		if err != nil {
			return nil, err
		}
		if !nonEmpty {
			root = nil
		}
	}
	explicitPolicy := c.explicitPolicy
	if final {
		explicitPolicy = mergeJavaExplicitPolicy(explicitPolicy, ext, selfIssued, true)
	}
	if explicitPolicy == 0 && root == nil {
		return nil, errors.New("non-null policy tree required and policy tree is null")
	}
	return root, nil
}

// processCertificatePolicies extends the tree with the certificate's policies (RFC 5280 6.1.3 (d)) and reports
// whether the pruned tree is not empty. Policy qualifiers of a critical extension are rejected, as the default
// PKIXParameters request.
func (c *treePolicyChecker) processCertificatePolicies(
	root *treeNode, policies *javaCertificatePolicies, selfIssued, final bool,
) (bool, error) {
	foundAnyPolicy := false
	for _, p := range policies.policies {
		if p.oid == anyPolicyOID {
			foundAnyPolicy = true
			continue
		}
		if p.hasQualifiers && policies.critical {
			return false, errors.New("critical policy qualifiers present in certificate")
		}
		if !c.processParents(root, p.oid, false) {
			c.processParents(root, p.oid, true)
		}
	}
	if foundAnyPolicy && (c.inhibitAnyPolicy > 0 || (!final && selfIssued)) {
		c.processParents(root, anyPolicyOID, true)
	}
	root.prune(c.certIndex)
	return len(root.children) != 0, nil
}

func (c *treePolicyChecker) processParents(root *treeNode, policy string, matchAny bool) bool {
	parents := root.nodesExpected(c.certIndex-1, policy, matchAny)
	for _, parent := range parents {
		if policy != anyPolicyOID {
			newTreeNode(parent, policy, policy, false)
			continue
		}
		for _, expected := range slices.Clone(parent.expected) {
			if !slices.ContainsFunc(parent.children, func(child *treeNode) bool {
				return child.validPolicy == expected
			}) {
				newTreeNode(parent, expected, expected, false)
			}
		}
	}
	return len(parents) > 0
}

// processPolicyMappings applies the certificate's policy mappings (RFC 5280 6.1.4 (a) and (b)) and reports
// whether the tree is not empty afterwards.
func (c *treePolicyChecker) processPolicyMappings(ext javaPathExtensions, root *treeNode) (bool, error) {
	childDeleted := false
	for _, m := range ext.mappings {
		if m.issuerDomain == anyPolicyOID {
			return false, errors.New("encountered an issuerDomainPolicy of ANY_POLICY")
		}
		if m.subjectDomain == anyPolicyOID {
			return false, errors.New("encountered a subjectDomainPolicy of ANY_POLICY")
		}
		if c.applyPolicyMapping(root, m) {
			childDeleted = true
		}
	}
	if childDeleted {
		root.prune(c.certIndex)
	}
	return len(root.children) != 0, nil
}

// applyPolicyMapping maps the nodes of the issuer domain policy, or deletes them if mapping is inhibited, and
// reports whether it deleted a node.
func (c *treePolicyChecker) applyPolicyMapping(root *treeNode, m javaPolicyMapping) bool {
	mappingAllowed := c.policyMapping > 0 || c.policyMapping == -1
	valid := root.nodesValid(c.certIndex, m.issuerDomain)
	if len(valid) == 0 {
		if mappingAllowed {
			for _, anyNode := range root.nodesValid(c.certIndex, anyPolicyOID) {
				newTreeNode(anyNode.parent, m.issuerDomain, m.subjectDomain, true)
			}
		}
		return false
	}
	deleted := false
	for _, node := range valid {
		switch {
		case mappingAllowed:
			node.addExpected(m.subjectDomain)
		case c.policyMapping == 0:
			node.parent.deleteChild(node)
			deleted = true
		}
	}
	return deleted
}

const randomPolicies = 4 // Few policies, so that they often match.

func randomPolicy(r *rand.Rand, anyPercent int) string {
	if r.IntN(100) < anyPercent {
		return anyPolicyOID
	}
	return "1." + strconv.Itoa(r.IntN(randomPolicies))
}

func randomPolicyExtensions(r *rand.Rand) javaPathExtensions {
	constraint := func() int {
		if r.IntN(4) != 0 {
			return -1
		}
		return r.IntN(3)
	}
	ext := javaPathExtensions{requireExplicit: constraint(), inhibitMapping: constraint(), skipCerts: constraint()}
	if r.IntN(20) != 0 {
		ext.policies = &javaCertificatePolicies{critical: r.IntN(2) == 0}
		for range 1 + r.IntN(randomPolicies) {
			ext.policies.policies = append(ext.policies.policies,
				javaPolicyInformation{oid: randomPolicy(r, 30), hasQualifiers: r.IntN(100) == 0})
		}
	}
	for range r.IntN(5) {
		ext.mappings = append(ext.mappings,
			javaPolicyMapping{issuerDomain: randomPolicy(r, 1), subjectDomain: randomPolicy(r, 1)})
	}
	return ext
}

// TestJavaPolicyCheckerMatchesTree checks on random chains that merging the nodes of a level does not change the
// results of Java's algorithm.
func TestJavaPolicyCheckerMatchesTree(t *testing.T) {
	const chains = 200_000
	r := rand.New(rand.NewPCG(1, 2))
	var withTree, withoutTree, rejected int
	for range chains {
		n := 2 + r.IntN(4)
		merged, tree := newJavaPolicyChecker(n), newTreePolicyChecker(n)
		var err error
		for i := 0; i < n && err == nil; i++ {
			ext, selfIssued, final := randomPolicyExtensions(r), r.IntN(4) == 0, i == n-1
			err = tree.check(ext, selfIssued, final)
			require.Equal(t, err, merged.check(ext, selfIssued, final))
			if err == nil {
				require.Equal(t, tree.root == nil, len(merged.level) == 0)
			}
		}
		switch {
		case err != nil:
			rejected++
		case tree.root != nil:
			withTree++
		default:
			withoutTree++
		}
	}
	for _, count := range []int{withTree, withoutTree, rejected} {
		require.Greater(t, count, chains/100)
	}
}

// policyMappingChain is a valid chain whose policy tree has a node for every pair of the policies of the first and
// the second certificates.
func policyMappingChain(t testing.TB) builtChain {
	const n = 200
	id := func(group, i int) asn1.ObjectIdentifier { return asn1.ObjectIdentifier{1, group + i/128, i % 128} }
	policies := func(ids ...asn1.ObjectIdentifier) pkix.Extension {
		var p []testPolicy
		for _, i := range ids {
			p = append(p, testPolicy{oid: i})
		}
		return testCertificatePolicies(false, p...)
	}
	with := func(e ...pkix.Extension) chainCert {
		return withTemplate(func(c *x509.Certificate) { c.ExtraExtensions = e })
	}
	common := id(20, 0)
	var first, toCommon, fromCommon, last, leaf []asn1.ObjectIdentifier
	for i := range n {
		first = append(first, id(0, i))
		toCommon = append(toCommon, id(0, i), common)
		fromCommon = append(fromCommon, common, id(5, i))
		last = append(last, id(5, i), id(10, i))
		leaf = append(leaf, id(10, i))
	}
	return chainSpec{
		cas: []chainCert{
			with(policies(first...), testPolicyMappings(toCommon...)),
			with(policies(common), testPolicyMappings(fromCommon...)),
			with(policies(testAnyPolicy()), testPolicyMappings(last...)),
		},
		leaf: with(policies(leaf...)),
	}.build(t)
}

// TestPolicyMappingsDoNotMultiplyNodes checks the size of the policy levels of a chain with multiplying mappings.
func TestPolicyMappingsDoNotMultiplyNodes(t *testing.T) {
	const maxNodes = 201 // The policies of the last certificate and the common one.
	chain := policyMappingChain(t)
	_, err := ValidateCertificateChainOffline(chain.certs, chain.crls, testChainTime().UnixMilli())
	require.NoError(t, err)
	checker := newJavaPolicyChecker(len(chain.certs) - 1)
	for i := len(chain.certs) - 2; i >= 0; i-- {
		cert, cErr := x509.ParseCertificate(chain.certs[i])
		require.NoError(t, cErr)
		ext, cErr := parseJavaPathExtensions(cert)
		require.NoError(t, cErr)
		require.NoError(t, checker.check(ext, false, i == 0))
		require.NotEmpty(t, checker.level)
		require.LessOrEqual(t, len(checker.level), maxNodes)
	}
}

func BenchmarkPolicyMappings(b *testing.B) {
	chain := policyMappingChain(b)
	for b.Loop() {
		if _, err := ValidateCertificateChainOffline(chain.certs, chain.crls, testChainTime().UnixMilli()); err != nil {
			b.Fatal(err)
		}
	}
}
