<?php

namespace FlowCatalyst\Generated\Normalizer;

use Jane\Component\JsonSchemaRuntime\Reference;
use FlowCatalyst\Generated\Runtime\Normalizer\CheckArray;
use FlowCatalyst\Generated\Runtime\Normalizer\ValidatorTrait;
use Symfony\Component\Serializer\Normalizer\DenormalizerAwareInterface;
use Symfony\Component\Serializer\Normalizer\DenormalizerAwareTrait;
use Symfony\Component\Serializer\Normalizer\DenormalizerInterface;
use Symfony\Component\Serializer\Normalizer\NormalizerAwareInterface;
use Symfony\Component\Serializer\Normalizer\NormalizerAwareTrait;
use Symfony\Component\Serializer\Normalizer\NormalizerInterface;
class FieldPolicyResponseNormalizer implements DenormalizerInterface, NormalizerInterface, DenormalizerAwareInterface, NormalizerAwareInterface
{
    use DenormalizerAwareTrait;
    use NormalizerAwareTrait;
    use CheckArray;
    use ValidatorTrait;
    public function supportsDenormalization(mixed $data, string $type, ?string $format = null, array $context = []): bool
    {
        return $type === \FlowCatalyst\Generated\Model\FieldPolicyResponse::class;
    }
    public function supportsNormalization(mixed $data, ?string $format = null, array $context = []): bool
    {
        return is_object($data) && get_class($data) === \FlowCatalyst\Generated\Model\FieldPolicyResponse::class;
    }
    public function denormalize(mixed $data, string $type, ?string $format = null, array $context = []): mixed
    {
        $object = new \FlowCatalyst\Generated\Model\FieldPolicyResponse();
        if (null === $data || false === \is_array($data)) {
            return $object;
        }
        if (isset($data['$ref']) && !isset($data['type']) && !isset($data['properties']) && !isset($data['allOf'])) {
            return new Reference($data['$ref'], $context['document-origin']);
        }
        if (isset($data['$recursiveRef'])) {
            return new Reference($data['$recursiveRef'], $context['document-origin']);
        }
        if (\array_key_exists('badgeOnlyLogin', $data) && \is_int($data['badgeOnlyLogin'])) {
            $data['badgeOnlyLogin'] = (bool) $data['badgeOnlyLogin'];
        }
        if (\array_key_exists('isDefault', $data) && \is_int($data['isDefault'])) {
            $data['isDefault'] = (bool) $data['isDefault'];
        }
        if (\array_key_exists('photosEnabled', $data) && \is_int($data['photosEnabled'])) {
            $data['photosEnabled'] = (bool) $data['photosEnabled'];
        }
        if (\array_key_exists('requireAttestation', $data) && \is_int($data['requireAttestation'])) {
            $data['requireAttestation'] = (bool) $data['requireAttestation'];
        }
        if (\array_key_exists('requireEnrolledDevice', $data) && \is_int($data['requireEnrolledDevice'])) {
            $data['requireEnrolledDevice'] = (bool) $data['requireEnrolledDevice'];
        }
        if (\array_key_exists('unlockKeysEnabled', $data) && \is_int($data['unlockKeysEnabled'])) {
            $data['unlockKeysEnabled'] = (bool) $data['unlockKeysEnabled'];
        }
        if (\array_key_exists('workerMaySetOwnPhoto', $data) && \is_int($data['workerMaySetOwnPhoto'])) {
            $data['workerMaySetOwnPhoto'] = (bool) $data['workerMaySetOwnPhoto'];
        }
        if (\array_key_exists('$schema', $data) && $data['$schema'] !== null) {
            $object->setDollarSchema($data['$schema']);
        }
        elseif (\array_key_exists('$schema', $data) && $data['$schema'] === null) {
            $object->setDollarSchema(null);
        }
        if (\array_key_exists('badgeOnlyLogin', $data) && $data['badgeOnlyLogin'] !== null) {
            $object->setBadgeOnlyLogin($data['badgeOnlyLogin']);
        }
        elseif (\array_key_exists('badgeOnlyLogin', $data) && $data['badgeOnlyLogin'] === null) {
            $object->setBadgeOnlyLogin(null);
        }
        if (\array_key_exists('clientId', $data) && $data['clientId'] !== null) {
            $object->setClientId($data['clientId']);
        }
        elseif (\array_key_exists('clientId', $data) && $data['clientId'] === null) {
            $object->setClientId(null);
        }
        if (\array_key_exists('hardLockThreshold', $data) && $data['hardLockThreshold'] !== null) {
            $object->setHardLockThreshold($data['hardLockThreshold']);
        }
        elseif (\array_key_exists('hardLockThreshold', $data) && $data['hardLockThreshold'] === null) {
            $object->setHardLockThreshold(null);
        }
        if (\array_key_exists('impersonationMaxSecs', $data) && $data['impersonationMaxSecs'] !== null) {
            $object->setImpersonationMaxSecs($data['impersonationMaxSecs']);
        }
        elseif (\array_key_exists('impersonationMaxSecs', $data) && $data['impersonationMaxSecs'] === null) {
            $object->setImpersonationMaxSecs(null);
        }
        if (\array_key_exists('isDefault', $data) && $data['isDefault'] !== null) {
            $object->setIsDefault($data['isDefault']);
        }
        elseif (\array_key_exists('isDefault', $data) && $data['isDefault'] === null) {
            $object->setIsDefault(null);
        }
        if (\array_key_exists('lockedMembers', $data) && $data['lockedMembers'] !== null) {
            $values = [];
            foreach ($data['lockedMembers'] as $value) {
                $values[] = $value;
            }
            $object->setLockedMembers($values);
        }
        elseif (\array_key_exists('lockedMembers', $data) && $data['lockedMembers'] === null) {
            $object->setLockedMembers(null);
        }
        if (\array_key_exists('personalIdleSecs', $data) && $data['personalIdleSecs'] !== null) {
            $object->setPersonalIdleSecs($data['personalIdleSecs']);
        }
        elseif (\array_key_exists('personalIdleSecs', $data) && $data['personalIdleSecs'] === null) {
            $object->setPersonalIdleSecs(null);
        }
        if (\array_key_exists('photosEnabled', $data) && $data['photosEnabled'] !== null) {
            $object->setPhotosEnabled($data['photosEnabled']);
        }
        elseif (\array_key_exists('photosEnabled', $data) && $data['photosEnabled'] === null) {
            $object->setPhotosEnabled(null);
        }
        if (\array_key_exists('pinMinLength', $data) && $data['pinMinLength'] !== null) {
            $object->setPinMinLength($data['pinMinLength']);
        }
        elseif (\array_key_exists('pinMinLength', $data) && $data['pinMinLength'] === null) {
            $object->setPinMinLength(null);
        }
        if (\array_key_exists('pinReauthDays', $data) && $data['pinReauthDays'] !== null) {
            $object->setPinReauthDays($data['pinReauthDays']);
        }
        elseif (\array_key_exists('pinReauthDays', $data) && $data['pinReauthDays'] === null) {
            $object->setPinReauthDays(null);
        }
        if (\array_key_exists('requireAttestation', $data) && $data['requireAttestation'] !== null) {
            $object->setRequireAttestation($data['requireAttestation']);
        }
        elseif (\array_key_exists('requireAttestation', $data) && $data['requireAttestation'] === null) {
            $object->setRequireAttestation(null);
        }
        if (\array_key_exists('requireEnrolledDevice', $data) && $data['requireEnrolledDevice'] !== null) {
            $object->setRequireEnrolledDevice($data['requireEnrolledDevice']);
        }
        elseif (\array_key_exists('requireEnrolledDevice', $data) && $data['requireEnrolledDevice'] === null) {
            $object->setRequireEnrolledDevice(null);
        }
        if (\array_key_exists('sharedIdleSecs', $data) && $data['sharedIdleSecs'] !== null) {
            $object->setSharedIdleSecs($data['sharedIdleSecs']);
        }
        elseif (\array_key_exists('sharedIdleSecs', $data) && $data['sharedIdleSecs'] === null) {
            $object->setSharedIdleSecs(null);
        }
        if (\array_key_exists('shiftMaxSecs', $data) && $data['shiftMaxSecs'] !== null) {
            $object->setShiftMaxSecs($data['shiftMaxSecs']);
        }
        elseif (\array_key_exists('shiftMaxSecs', $data) && $data['shiftMaxSecs'] === null) {
            $object->setShiftMaxSecs(null);
        }
        if (\array_key_exists('softLockSecs', $data) && $data['softLockSecs'] !== null) {
            $object->setSoftLockSecs($data['softLockSecs']);
        }
        elseif (\array_key_exists('softLockSecs', $data) && $data['softLockSecs'] === null) {
            $object->setSoftLockSecs(null);
        }
        if (\array_key_exists('softLockThreshold', $data) && $data['softLockThreshold'] !== null) {
            $object->setSoftLockThreshold($data['softLockThreshold']);
        }
        elseif (\array_key_exists('softLockThreshold', $data) && $data['softLockThreshold'] === null) {
            $object->setSoftLockThreshold(null);
        }
        if (\array_key_exists('unenrolledIdleSecs', $data) && $data['unenrolledIdleSecs'] !== null) {
            $object->setUnenrolledIdleSecs($data['unenrolledIdleSecs']);
        }
        elseif (\array_key_exists('unenrolledIdleSecs', $data) && $data['unenrolledIdleSecs'] === null) {
            $object->setUnenrolledIdleSecs(null);
        }
        if (\array_key_exists('unlockKeyAttestation', $data) && $data['unlockKeyAttestation'] !== null) {
            $object->setUnlockKeyAttestation($data['unlockKeyAttestation']);
        }
        elseif (\array_key_exists('unlockKeyAttestation', $data) && $data['unlockKeyAttestation'] === null) {
            $object->setUnlockKeyAttestation(null);
        }
        if (\array_key_exists('unlockKeysEnabled', $data) && $data['unlockKeysEnabled'] !== null) {
            $object->setUnlockKeysEnabled($data['unlockKeysEnabled']);
        }
        elseif (\array_key_exists('unlockKeysEnabled', $data) && $data['unlockKeysEnabled'] === null) {
            $object->setUnlockKeysEnabled(null);
        }
        if (\array_key_exists('updatedAt', $data) && $data['updatedAt'] !== null) {
            $date = \DateTime::createFromFormat('Y-m-d\TH:i:sP', $data['updatedAt']);
            if (false === $date) {
                if (is_string($data['updatedAt']) and 1 === preg_match('/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/', $data['updatedAt'])) {
                    try {
                        $date = new \DateTime($data['updatedAt']);
                    } catch (\Exception) {
                        throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['updatedAt'], 'Y-m-d\TH:i:sP');
                    }
                } else {
                    throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['updatedAt'], 'Y-m-d\TH:i:sP');
                }
            }
            $object->setUpdatedAt($date);
        }
        elseif (\array_key_exists('updatedAt', $data) && $data['updatedAt'] === null) {
            $object->setUpdatedAt(null);
        }
        if (\array_key_exists('workerCodeDigits', $data) && $data['workerCodeDigits'] !== null) {
            $object->setWorkerCodeDigits($data['workerCodeDigits']);
        }
        elseif (\array_key_exists('workerCodeDigits', $data) && $data['workerCodeDigits'] === null) {
            $object->setWorkerCodeDigits(null);
        }
        if (\array_key_exists('workerMaySetOwnPhoto', $data) && $data['workerMaySetOwnPhoto'] !== null) {
            $object->setWorkerMaySetOwnPhoto($data['workerMaySetOwnPhoto']);
        }
        elseif (\array_key_exists('workerMaySetOwnPhoto', $data) && $data['workerMaySetOwnPhoto'] === null) {
            $object->setWorkerMaySetOwnPhoto(null);
        }
        return $object;
    }
    public function normalize(mixed $data, ?string $format = null, array $context = []): array|string|int|float|bool|\ArrayObject|null
    {
        $dataArray = [];
        $dataArray['badgeOnlyLogin'] = $data->getBadgeOnlyLogin();
        $dataArray['clientId'] = $data->getClientId();
        $dataArray['hardLockThreshold'] = $data->getHardLockThreshold();
        $dataArray['impersonationMaxSecs'] = $data->getImpersonationMaxSecs();
        $dataArray['isDefault'] = $data->getIsDefault();
        $values = [];
        foreach ($data->getLockedMembers() as $value) {
            $values[] = $value;
        }
        $dataArray['lockedMembers'] = $values;
        $dataArray['personalIdleSecs'] = $data->getPersonalIdleSecs();
        $dataArray['photosEnabled'] = $data->getPhotosEnabled();
        $dataArray['pinMinLength'] = $data->getPinMinLength();
        $dataArray['pinReauthDays'] = $data->getPinReauthDays();
        $dataArray['requireAttestation'] = $data->getRequireAttestation();
        $dataArray['requireEnrolledDevice'] = $data->getRequireEnrolledDevice();
        $dataArray['sharedIdleSecs'] = $data->getSharedIdleSecs();
        $dataArray['shiftMaxSecs'] = $data->getShiftMaxSecs();
        $dataArray['softLockSecs'] = $data->getSoftLockSecs();
        $dataArray['softLockThreshold'] = $data->getSoftLockThreshold();
        $dataArray['unenrolledIdleSecs'] = $data->getUnenrolledIdleSecs();
        $dataArray['unlockKeyAttestation'] = $data->getUnlockKeyAttestation();
        $dataArray['unlockKeysEnabled'] = $data->getUnlockKeysEnabled();
        if ($data->isInitialized('updatedAt') && null !== $data->getUpdatedAt()) {
            $dataArray['updatedAt'] = $data->getUpdatedAt()->format('Y-m-d\TH:i:sP');
        }
        $dataArray['workerCodeDigits'] = $data->getWorkerCodeDigits();
        $dataArray['workerMaySetOwnPhoto'] = $data->getWorkerMaySetOwnPhoto();
        return $dataArray;
    }
    public function getSupportedTypes(?string $format = null): array
    {
        return [\FlowCatalyst\Generated\Model\FieldPolicyResponse::class => false];
    }
}