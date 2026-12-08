<?php

namespace FlowCatalyst\Generated\Model;

use FlowCatalyst\Generated\Runtime\AdditionalAndPatternProperties;
use FlowCatalyst\Generated\Runtime\AdditionalPropertiesInterface;
class CreateOAuthClientRequest implements AdditionalPropertiesInterface
{
    use AdditionalAndPatternProperties;
    /**
     * @var array
     */
    protected $initialized = [];
    public function isInitialized($property): bool
    {
        return array_key_exists($property, $this->initialized);
    }
    /**
     * A URL to the JSON Schema for this object.
     *
     * @var string|null
     */
    protected $dollarSchema;
    /**
     * Algorithm that signs access tokens issued to this client. Omitted = the platform default (FC_JWT_ACCESS_TOKEN_ALG, RS256 unless overridden); ML-DSA-65 is post-quantum (FIPS 204). Choose ML-DSA-65 only when every service that verifies this client's access tokens can verify ML-DSA-65.
     *
     * @var string|null
     */
    protected $accessTokenSignedResponseAlg;
    /**
     * @var list<string>|null
     */
    protected $allowedOrigins;
    /**
     * @var bool|null
     */
    protected $apiAccess;
    /**
     * @var list<string>|null
     */
    protected $applicationIds;
    /**
     * @var string|null
     */
    protected $clientName;
    /**
     * PUBLIC or CONFIDENTIAL
     *
     * @var string|null
     */
    protected $clientType;
    /**
     * @var list<string>|null
     */
    protected $defaultScopes;
    /**
     * @var list<string>|null
     */
    protected $grantTypes;
    /**
     * Algorithm that signs ID tokens issued to this client (OIDC id_token_signed_response_alg). Default RS256; EdDSA is Ed25519 (RFC 8037); ML-DSA-65 is post-quantum (FIPS 204).
     *
     * @var string|null
     */
    protected $idTokenSignedResponseAlg;
    /**
     * @var bool|null
     */
    protected $pkceRequired;
    /**
     * @var string|null
     */
    protected $portalAppId;
    /**
     * @var string|null
     */
    protected $portalClientId;
    /**
     * @var list<string>|null
     */
    protected $postLogoutRedirectUris;
    /**
     * @var string|null
     */
    protected $principalId;
    /**
     * Replaces the template's path before the credential name; must lie under the platform's publishing prefix.
     *
     * @var string|null
     */
    protected $publishBasePath;
    /**
     * Also publish the client id and secret to the configured store (Parameter Store). Omitted takes the platform default (never for a PUBLIC client or one belonging to a service account); true is refused 400 CREDENTIAL_PUBLISHING_UNAVAILABLE when publishing is not configured, CREDENTIAL_PUBLISHING_NOT_CONFIDENTIAL for a PUBLIC client, CREDENTIAL_PUBLISHING_LINKED for a service account's client.
     *
     * @var bool|null
     */
    protected $publishCredentials;
    /**
     * @var list<string>|null
     */
    protected $redirectUris;
    /**
     * A URL to the JSON Schema for this object.
     *
     * @return string|null
     */
    public function getDollarSchema(): ?string
    {
        return $this->dollarSchema;
    }
    /**
     * A URL to the JSON Schema for this object.
     *
     * @param string|null $dollarSchema
     *
     * @return self
     */
    public function setDollarSchema(?string $dollarSchema): self
    {
        $this->initialized['dollarSchema'] = true;
        $this->dollarSchema = $dollarSchema;
        return $this;
    }
    /**
     * Algorithm that signs access tokens issued to this client. Omitted = the platform default (FC_JWT_ACCESS_TOKEN_ALG, RS256 unless overridden); ML-DSA-65 is post-quantum (FIPS 204). Choose ML-DSA-65 only when every service that verifies this client's access tokens can verify ML-DSA-65.
     *
     * @return string|null
     */
    public function getAccessTokenSignedResponseAlg(): ?string
    {
        return $this->accessTokenSignedResponseAlg;
    }
    /**
     * Algorithm that signs access tokens issued to this client. Omitted = the platform default (FC_JWT_ACCESS_TOKEN_ALG, RS256 unless overridden); ML-DSA-65 is post-quantum (FIPS 204). Choose ML-DSA-65 only when every service that verifies this client's access tokens can verify ML-DSA-65.
     *
     * @param string|null $accessTokenSignedResponseAlg
     *
     * @return self
     */
    public function setAccessTokenSignedResponseAlg(?string $accessTokenSignedResponseAlg): self
    {
        $this->initialized['accessTokenSignedResponseAlg'] = true;
        $this->accessTokenSignedResponseAlg = $accessTokenSignedResponseAlg;
        return $this;
    }
    /**
     * @return list<string>|null
     */
    public function getAllowedOrigins(): ?array
    {
        return $this->allowedOrigins;
    }
    /**
     * @param list<string>|null $allowedOrigins
     *
     * @return self
     */
    public function setAllowedOrigins(?array $allowedOrigins): self
    {
        $this->initialized['allowedOrigins'] = true;
        $this->allowedOrigins = $allowedOrigins;
        return $this;
    }
    /**
     * @return bool|null
     */
    public function getApiAccess(): ?bool
    {
        return $this->apiAccess;
    }
    /**
     * @param bool|null $apiAccess
     *
     * @return self
     */
    public function setApiAccess(?bool $apiAccess): self
    {
        $this->initialized['apiAccess'] = true;
        $this->apiAccess = $apiAccess;
        return $this;
    }
    /**
     * @return list<string>|null
     */
    public function getApplicationIds(): ?array
    {
        return $this->applicationIds;
    }
    /**
     * @param list<string>|null $applicationIds
     *
     * @return self
     */
    public function setApplicationIds(?array $applicationIds): self
    {
        $this->initialized['applicationIds'] = true;
        $this->applicationIds = $applicationIds;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getClientName(): ?string
    {
        return $this->clientName;
    }
    /**
     * @param string|null $clientName
     *
     * @return self
     */
    public function setClientName(?string $clientName): self
    {
        $this->initialized['clientName'] = true;
        $this->clientName = $clientName;
        return $this;
    }
    /**
     * PUBLIC or CONFIDENTIAL
     *
     * @return string|null
     */
    public function getClientType(): ?string
    {
        return $this->clientType;
    }
    /**
     * PUBLIC or CONFIDENTIAL
     *
     * @param string|null $clientType
     *
     * @return self
     */
    public function setClientType(?string $clientType): self
    {
        $this->initialized['clientType'] = true;
        $this->clientType = $clientType;
        return $this;
    }
    /**
     * @return list<string>|null
     */
    public function getDefaultScopes(): ?array
    {
        return $this->defaultScopes;
    }
    /**
     * @param list<string>|null $defaultScopes
     *
     * @return self
     */
    public function setDefaultScopes(?array $defaultScopes): self
    {
        $this->initialized['defaultScopes'] = true;
        $this->defaultScopes = $defaultScopes;
        return $this;
    }
    /**
     * @return list<string>|null
     */
    public function getGrantTypes(): ?array
    {
        return $this->grantTypes;
    }
    /**
     * @param list<string>|null $grantTypes
     *
     * @return self
     */
    public function setGrantTypes(?array $grantTypes): self
    {
        $this->initialized['grantTypes'] = true;
        $this->grantTypes = $grantTypes;
        return $this;
    }
    /**
     * Algorithm that signs ID tokens issued to this client (OIDC id_token_signed_response_alg). Default RS256; EdDSA is Ed25519 (RFC 8037); ML-DSA-65 is post-quantum (FIPS 204).
     *
     * @return string|null
     */
    public function getIdTokenSignedResponseAlg(): ?string
    {
        return $this->idTokenSignedResponseAlg;
    }
    /**
     * Algorithm that signs ID tokens issued to this client (OIDC id_token_signed_response_alg). Default RS256; EdDSA is Ed25519 (RFC 8037); ML-DSA-65 is post-quantum (FIPS 204).
     *
     * @param string|null $idTokenSignedResponseAlg
     *
     * @return self
     */
    public function setIdTokenSignedResponseAlg(?string $idTokenSignedResponseAlg): self
    {
        $this->initialized['idTokenSignedResponseAlg'] = true;
        $this->idTokenSignedResponseAlg = $idTokenSignedResponseAlg;
        return $this;
    }
    /**
     * @return bool|null
     */
    public function getPkceRequired(): ?bool
    {
        return $this->pkceRequired;
    }
    /**
     * @param bool|null $pkceRequired
     *
     * @return self
     */
    public function setPkceRequired(?bool $pkceRequired): self
    {
        $this->initialized['pkceRequired'] = true;
        $this->pkceRequired = $pkceRequired;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getPortalAppId(): ?string
    {
        return $this->portalAppId;
    }
    /**
     * @param string|null $portalAppId
     *
     * @return self
     */
    public function setPortalAppId(?string $portalAppId): self
    {
        $this->initialized['portalAppId'] = true;
        $this->portalAppId = $portalAppId;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getPortalClientId(): ?string
    {
        return $this->portalClientId;
    }
    /**
     * @param string|null $portalClientId
     *
     * @return self
     */
    public function setPortalClientId(?string $portalClientId): self
    {
        $this->initialized['portalClientId'] = true;
        $this->portalClientId = $portalClientId;
        return $this;
    }
    /**
     * @return list<string>|null
     */
    public function getPostLogoutRedirectUris(): ?array
    {
        return $this->postLogoutRedirectUris;
    }
    /**
     * @param list<string>|null $postLogoutRedirectUris
     *
     * @return self
     */
    public function setPostLogoutRedirectUris(?array $postLogoutRedirectUris): self
    {
        $this->initialized['postLogoutRedirectUris'] = true;
        $this->postLogoutRedirectUris = $postLogoutRedirectUris;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getPrincipalId(): ?string
    {
        return $this->principalId;
    }
    /**
     * @param string|null $principalId
     *
     * @return self
     */
    public function setPrincipalId(?string $principalId): self
    {
        $this->initialized['principalId'] = true;
        $this->principalId = $principalId;
        return $this;
    }
    /**
     * Replaces the template's path before the credential name; must lie under the platform's publishing prefix.
     *
     * @return string|null
     */
    public function getPublishBasePath(): ?string
    {
        return $this->publishBasePath;
    }
    /**
     * Replaces the template's path before the credential name; must lie under the platform's publishing prefix.
     *
     * @param string|null $publishBasePath
     *
     * @return self
     */
    public function setPublishBasePath(?string $publishBasePath): self
    {
        $this->initialized['publishBasePath'] = true;
        $this->publishBasePath = $publishBasePath;
        return $this;
    }
    /**
     * Also publish the client id and secret to the configured store (Parameter Store). Omitted takes the platform default (never for a PUBLIC client or one belonging to a service account); true is refused 400 CREDENTIAL_PUBLISHING_UNAVAILABLE when publishing is not configured, CREDENTIAL_PUBLISHING_NOT_CONFIDENTIAL for a PUBLIC client, CREDENTIAL_PUBLISHING_LINKED for a service account's client.
     *
     * @return bool|null
     */
    public function getPublishCredentials(): ?bool
    {
        return $this->publishCredentials;
    }
    /**
     * Also publish the client id and secret to the configured store (Parameter Store). Omitted takes the platform default (never for a PUBLIC client or one belonging to a service account); true is refused 400 CREDENTIAL_PUBLISHING_UNAVAILABLE when publishing is not configured, CREDENTIAL_PUBLISHING_NOT_CONFIDENTIAL for a PUBLIC client, CREDENTIAL_PUBLISHING_LINKED for a service account's client.
     *
     * @param bool|null $publishCredentials
     *
     * @return self
     */
    public function setPublishCredentials(?bool $publishCredentials): self
    {
        $this->initialized['publishCredentials'] = true;
        $this->publishCredentials = $publishCredentials;
        return $this;
    }
    /**
     * @return list<string>|null
     */
    public function getRedirectUris(): ?array
    {
        return $this->redirectUris;
    }
    /**
     * @param list<string>|null $redirectUris
     *
     * @return self
     */
    public function setRedirectUris(?array $redirectUris): self
    {
        $this->initialized['redirectUris'] = true;
        $this->redirectUris = $redirectUris;
        return $this;
    }
    public function definedProperties(): array
    {
        return ['dollarSchema' => ['$schema', 'getDollarSchema', 'setDollarSchema'], 'accessTokenSignedResponseAlg' => ['accessTokenSignedResponseAlg', 'getAccessTokenSignedResponseAlg', 'setAccessTokenSignedResponseAlg'], 'allowedOrigins' => ['allowedOrigins', 'getAllowedOrigins', 'setAllowedOrigins'], 'apiAccess' => ['apiAccess', 'getApiAccess', 'setApiAccess'], 'applicationIds' => ['applicationIds', 'getApplicationIds', 'setApplicationIds'], 'clientName' => ['clientName', 'getClientName', 'setClientName'], 'clientType' => ['clientType', 'getClientType', 'setClientType'], 'defaultScopes' => ['defaultScopes', 'getDefaultScopes', 'setDefaultScopes'], 'grantTypes' => ['grantTypes', 'getGrantTypes', 'setGrantTypes'], 'idTokenSignedResponseAlg' => ['idTokenSignedResponseAlg', 'getIdTokenSignedResponseAlg', 'setIdTokenSignedResponseAlg'], 'pkceRequired' => ['pkceRequired', 'getPkceRequired', 'setPkceRequired'], 'portalAppId' => ['portalAppId', 'getPortalAppId', 'setPortalAppId'], 'portalClientId' => ['portalClientId', 'getPortalClientId', 'setPortalClientId'], 'postLogoutRedirectUris' => ['postLogoutRedirectUris', 'getPostLogoutRedirectUris', 'setPostLogoutRedirectUris'], 'principalId' => ['principalId', 'getPrincipalId', 'setPrincipalId'], 'publishBasePath' => ['publishBasePath', 'getPublishBasePath', 'setPublishBasePath'], 'publishCredentials' => ['publishCredentials', 'getPublishCredentials', 'setPublishCredentials'], 'redirectUris' => ['redirectUris', 'getRedirectUris', 'setRedirectUris']];
    }
}