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
class FieldPolicyBoolMemberNormalizer implements DenormalizerInterface, NormalizerInterface, DenormalizerAwareInterface, NormalizerAwareInterface
{
    use DenormalizerAwareTrait;
    use NormalizerAwareTrait;
    use CheckArray;
    use ValidatorTrait;
    public function supportsDenormalization(mixed $data, string $type, ?string $format = null, array $context = []): bool
    {
        return $type === \FlowCatalyst\Generated\Model\FieldPolicyBoolMember::class;
    }
    public function supportsNormalization(mixed $data, ?string $format = null, array $context = []): bool
    {
        return is_object($data) && get_class($data) === \FlowCatalyst\Generated\Model\FieldPolicyBoolMember::class;
    }
    public function denormalize(mixed $data, string $type, ?string $format = null, array $context = []): mixed
    {
        $object = new \FlowCatalyst\Generated\Model\FieldPolicyBoolMember();
        if (null === $data || false === \is_array($data)) {
            return $object;
        }
        if (isset($data['$ref']) && !isset($data['type']) && !isset($data['properties']) && !isset($data['allOf'])) {
            return new Reference($data['$ref'], $context['document-origin']);
        }
        if (isset($data['$recursiveRef'])) {
            return new Reference($data['$recursiveRef'], $context['document-origin']);
        }
        if (\array_key_exists('effective', $data) && \is_int($data['effective'])) {
            $data['effective'] = (bool) $data['effective'];
        }
        if (\array_key_exists('locked', $data) && \is_int($data['locked'])) {
            $data['locked'] = (bool) $data['locked'];
        }
        if (\array_key_exists('override', $data) && \is_int($data['override'])) {
            $data['override'] = (bool) $data['override'];
        }
        if (\array_key_exists('overruled', $data) && \is_int($data['overruled'])) {
            $data['overruled'] = (bool) $data['overruled'];
        }
        if (\array_key_exists('effective', $data) && $data['effective'] !== null) {
            $object->setEffective($data['effective']);
        }
        elseif (\array_key_exists('effective', $data) && $data['effective'] === null) {
            $object->setEffective(null);
        }
        if (\array_key_exists('locked', $data) && $data['locked'] !== null) {
            $object->setLocked($data['locked']);
        }
        elseif (\array_key_exists('locked', $data) && $data['locked'] === null) {
            $object->setLocked(null);
        }
        if (\array_key_exists('override', $data) && $data['override'] !== null) {
            $object->setOverride($data['override']);
        }
        elseif (\array_key_exists('override', $data) && $data['override'] === null) {
            $object->setOverride(null);
        }
        if (\array_key_exists('overruled', $data) && $data['overruled'] !== null) {
            $object->setOverruled($data['overruled']);
        }
        elseif (\array_key_exists('overruled', $data) && $data['overruled'] === null) {
            $object->setOverruled(null);
        }
        if (\array_key_exists('source', $data) && $data['source'] !== null) {
            $object->setSource($data['source']);
        }
        elseif (\array_key_exists('source', $data) && $data['source'] === null) {
            $object->setSource(null);
        }
        return $object;
    }
    public function normalize(mixed $data, ?string $format = null, array $context = []): array|string|int|float|bool|\ArrayObject|null
    {
        $dataArray = [];
        $dataArray['effective'] = $data->getEffective();
        $dataArray['locked'] = $data->getLocked();
        $dataArray['override'] = $data->getOverride();
        $dataArray['overruled'] = $data->getOverruled();
        $dataArray['source'] = $data->getSource();
        return $dataArray;
    }
    public function getSupportedTypes(?string $format = null): array
    {
        return [\FlowCatalyst\Generated\Model\FieldPolicyBoolMember::class => false];
    }
}