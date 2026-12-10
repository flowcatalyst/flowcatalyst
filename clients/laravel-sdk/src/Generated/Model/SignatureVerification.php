<?php

namespace FlowCatalyst\Generated\Model;

class SignatureVerification
{
    /**
     * @var array
     */
    protected $initialized = [];
    public function isInitialized($property): bool
    {
        return array_key_exists($property, $this->initialized);
    }
    /**
     * For cms/pgp: allow legacy SHA-1 digests (off by default)
     *
     * @var bool|null
     */
    protected $allowLegacySha1;
    /**
     * True for self-contained signed bundles (signed ZIP for fcsig-v1, .p7m for cms, inline message for pgp); false for detached sidecars
     *
     * @var bool|null
     */
    protected $attached;
    /**
     * Detached signature file suffix for file sources when attached is false (e.g. .p7s, .fcsig.json, .asc)
     *
     * @var string|null
     */
    protected $detachedSuffix;
    /**
     * For fcsig-v1: required manifest issuer claim
     *
     * @var string|null
     */
    protected $expectedIssuer;
    /**
     * For fcsig-v1: required manifest purpose claim
     *
     * @var string|null
     */
    protected $expectedPurpose;
    /**
     * Signature format: fcsig-v1, cms (SAP SSF/STRUST PKCS#7), or pgp (OpenPGP)
     *
     * @var string|null
     */
    protected $format;
    /**
     * JWKS URL for fcsig-v1 verification (https)
     *
     * @var string|null
     */
    protected $jwksUrl;
    /**
     * Optional signer fingerprint pin (64-char SHA-256 hex for cms, 40-char hex for pgp)
     *
     * @var string|null
     */
    protected $pinFingerprint;
    /**
     * fcsig-v1 algorithm policy: classical (default), hybrid (classical + ML-DSA-65), or pq
     *
     * @var string|null
     */
    protected $policy;
    /**
     * For cms: treat trustSecret PEM as CA roots instead of pinned leaf certificates
     *
     * @var bool|null
     */
    protected $trustAsCa;
    /**
     * @var SecretRef|null
     */
    protected $trustSecret;
    /**
     * For cms/pgp: allow legacy SHA-1 digests (off by default)
     *
     * @return bool|null
     */
    public function getAllowLegacySha1(): ?bool
    {
        return $this->allowLegacySha1;
    }
    /**
     * For cms/pgp: allow legacy SHA-1 digests (off by default)
     *
     * @param bool|null $allowLegacySha1
     *
     * @return self
     */
    public function setAllowLegacySha1(?bool $allowLegacySha1): self
    {
        $this->initialized['allowLegacySha1'] = true;
        $this->allowLegacySha1 = $allowLegacySha1;
        return $this;
    }
    /**
     * True for self-contained signed bundles (signed ZIP for fcsig-v1, .p7m for cms, inline message for pgp); false for detached sidecars
     *
     * @return bool|null
     */
    public function getAttached(): ?bool
    {
        return $this->attached;
    }
    /**
     * True for self-contained signed bundles (signed ZIP for fcsig-v1, .p7m for cms, inline message for pgp); false for detached sidecars
     *
     * @param bool|null $attached
     *
     * @return self
     */
    public function setAttached(?bool $attached): self
    {
        $this->initialized['attached'] = true;
        $this->attached = $attached;
        return $this;
    }
    /**
     * Detached signature file suffix for file sources when attached is false (e.g. .p7s, .fcsig.json, .asc)
     *
     * @return string|null
     */
    public function getDetachedSuffix(): ?string
    {
        return $this->detachedSuffix;
    }
    /**
     * Detached signature file suffix for file sources when attached is false (e.g. .p7s, .fcsig.json, .asc)
     *
     * @param string|null $detachedSuffix
     *
     * @return self
     */
    public function setDetachedSuffix(?string $detachedSuffix): self
    {
        $this->initialized['detachedSuffix'] = true;
        $this->detachedSuffix = $detachedSuffix;
        return $this;
    }
    /**
     * For fcsig-v1: required manifest issuer claim
     *
     * @return string|null
     */
    public function getExpectedIssuer(): ?string
    {
        return $this->expectedIssuer;
    }
    /**
     * For fcsig-v1: required manifest issuer claim
     *
     * @param string|null $expectedIssuer
     *
     * @return self
     */
    public function setExpectedIssuer(?string $expectedIssuer): self
    {
        $this->initialized['expectedIssuer'] = true;
        $this->expectedIssuer = $expectedIssuer;
        return $this;
    }
    /**
     * For fcsig-v1: required manifest purpose claim
     *
     * @return string|null
     */
    public function getExpectedPurpose(): ?string
    {
        return $this->expectedPurpose;
    }
    /**
     * For fcsig-v1: required manifest purpose claim
     *
     * @param string|null $expectedPurpose
     *
     * @return self
     */
    public function setExpectedPurpose(?string $expectedPurpose): self
    {
        $this->initialized['expectedPurpose'] = true;
        $this->expectedPurpose = $expectedPurpose;
        return $this;
    }
    /**
     * Signature format: fcsig-v1, cms (SAP SSF/STRUST PKCS#7), or pgp (OpenPGP)
     *
     * @return string|null
     */
    public function getFormat(): ?string
    {
        return $this->format;
    }
    /**
     * Signature format: fcsig-v1, cms (SAP SSF/STRUST PKCS#7), or pgp (OpenPGP)
     *
     * @param string|null $format
     *
     * @return self
     */
    public function setFormat(?string $format): self
    {
        $this->initialized['format'] = true;
        $this->format = $format;
        return $this;
    }
    /**
     * JWKS URL for fcsig-v1 verification (https)
     *
     * @return string|null
     */
    public function getJwksUrl(): ?string
    {
        return $this->jwksUrl;
    }
    /**
     * JWKS URL for fcsig-v1 verification (https)
     *
     * @param string|null $jwksUrl
     *
     * @return self
     */
    public function setJwksUrl(?string $jwksUrl): self
    {
        $this->initialized['jwksUrl'] = true;
        $this->jwksUrl = $jwksUrl;
        return $this;
    }
    /**
     * Optional signer fingerprint pin (64-char SHA-256 hex for cms, 40-char hex for pgp)
     *
     * @return string|null
     */
    public function getPinFingerprint(): ?string
    {
        return $this->pinFingerprint;
    }
    /**
     * Optional signer fingerprint pin (64-char SHA-256 hex for cms, 40-char hex for pgp)
     *
     * @param string|null $pinFingerprint
     *
     * @return self
     */
    public function setPinFingerprint(?string $pinFingerprint): self
    {
        $this->initialized['pinFingerprint'] = true;
        $this->pinFingerprint = $pinFingerprint;
        return $this;
    }
    /**
     * fcsig-v1 algorithm policy: classical (default), hybrid (classical + ML-DSA-65), or pq
     *
     * @return string|null
     */
    public function getPolicy(): ?string
    {
        return $this->policy;
    }
    /**
     * fcsig-v1 algorithm policy: classical (default), hybrid (classical + ML-DSA-65), or pq
     *
     * @param string|null $policy
     *
     * @return self
     */
    public function setPolicy(?string $policy): self
    {
        $this->initialized['policy'] = true;
        $this->policy = $policy;
        return $this;
    }
    /**
     * For cms: treat trustSecret PEM as CA roots instead of pinned leaf certificates
     *
     * @return bool|null
     */
    public function getTrustAsCa(): ?bool
    {
        return $this->trustAsCa;
    }
    /**
     * For cms: treat trustSecret PEM as CA roots instead of pinned leaf certificates
     *
     * @param bool|null $trustAsCa
     *
     * @return self
     */
    public function setTrustAsCa(?bool $trustAsCa): self
    {
        $this->initialized['trustAsCa'] = true;
        $this->trustAsCa = $trustAsCa;
        return $this;
    }
    /**
     * @return SecretRef|null
     */
    public function getTrustSecret(): ?SecretRef
    {
        return $this->trustSecret;
    }
    /**
     * @param SecretRef|null $trustSecret
     *
     * @return self
     */
    public function setTrustSecret(?SecretRef $trustSecret): self
    {
        $this->initialized['trustSecret'] = true;
        $this->trustSecret = $trustSecret;
        return $this;
    }
}